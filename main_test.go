package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestReadMessageUnmaskedText(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		_, _ = server.Write([]byte{0x81, 0x05})
		_, _ = io.WriteString(server, "hello")
	}()
	ws := &webSocket{conn: client, read: bufio.NewReader(client)}
	got, err := ws.readMessage()
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != "hello" {
		t.Fatalf("readMessage() = %q, want %q", got, "hello")
	}
}

func TestOfferClickFeedbackWithoutServicePolling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the embedded UI script")
	}
	script := `
	const assert = require('node:assert/strict');
	const vm = require('node:vm');
	let source = '';
	process.stdin.setEncoding('utf8');
	process.stdin.on('data', chunk => source += chunk);
	process.stdin.on('end', () => {
		const findAll = (node, match, found = []) => {
			if (Array.isArray(node)) node.forEach(child => findAll(child, match, found));
			else if (node && typeof node === 'object') {
				if (match(node)) found.push(node);
				if (node.props) findAll(node.props.children, match, found);
			}
			return found;
		};
		const textOf = node => typeof node === 'string' ? node
			: Array.isArray(node) ? node.map(textOf).join('')
			: node && node.props ? textOf(node.props.children) : '';
		const makeOffer = (id, extra = {}) => ({
			id, name: 'Offer ' + id, summary: 'Summary', description: 'Description',
			version: '0.20.0', stage: 'stable', arch: 'aarch64', homepage: 'https://example.com',
			install: { steps: [{ explain: 'Installs for your user.' }] },
			actions: { uninstall: { steps: [{}] } },
			source: { commit: '919bdfe8ca1091c84a9dc71f18e6672c12b40e61' },
			badge: { status: 'untested', label: 'Untested on SteamOS 0.5.11', blocked: false },
			...extra,
		});
		for (const installed of [false, true]) {
			const tag = Symbol.for('react.transitional.element');
			const memo = { type: () => ({
				$$typeof: tag,
				props: { tabs: [], onShowTab() {} },
			}) };
			const context = { window: {}, document: { querySelectorAll: () => [] }, console };
			let view, render, effect, cleanup;
			let mounted = false;
			const React = {
				useState: () => [0, () => render()],
				useEffect: callback => { if (!mounted) effect = callback; },
			};
			const patch = vm.runInNewContext('(' + source + ')', context);
			const steamTabs = memo.type;
			// An outdated script is removed and Steam's component restored before re-injection.
			patch.call(memo, React, 'outdated');
			assert.notEqual(memo.type, steamTabs);
			assert.deepEqual({ ...vm.runInNewContext(process.env.FM_CHECK, context) }, { installed: false, removed: true });
			assert.equal(memo.type, steamTabs);
			assert.equal(context.window.__FrameMarketPrototype, undefined);
			patch.call(memo, React, process.env.FM_VERSION);
			assert.equal({ ...vm.runInNewContext(process.env.FM_CHECK, context) }.installed, true);
			const state = context.window.__FrameMarketPrototype;
			const content = memo.type({ tab: 'FrameMarket' }).props.tabs[0].content;
			render = () => { view = content.type(); };
			render();
			cleanup = effect();
			mounted = true;
			assert.match(textOf(view), /Loading catalog/);

			const offer = makeOffer('io.github.example.first');
			const blocked = makeOffer('io.github.example.broken', {
				badge: { status: 'broken', label: 'Known broken on SteamOS 0.5.11', blocked: true },
			});
			const conflicting = makeOffer('io.github.example.conflict', {
				conflicts: [{ id: offer.id, reason: 'same hotkey' }],
			});
			const scriptOffer = makeOffer('io.github.example.script', {
				install: { method: 'script', steps: [{ explain: 'Run reviewed install steps.' }] },
			});
			const flatpakOffer = makeOffer('io.github.example.flatpak', {
				install: { method: 'flatpak', app: 'org.example.Tool', commit: 'a'.repeat(64) },
			});
			const wizardOffer = makeOffer('io.github.example.wizard', {
				install: { method: 'wizard', file: 'setup.AppImage', run: ['${WORKDIR}/setup.AppImage'] },
			});
			state.catalog = { status: 'Catalog 7', sequence: 7, offers: [offer, blocked, conflicting, scriptOffer, flatpakOffer, wizardOffer] };
			state.offers[offer.id] = { installed, status: installed ? 'Installed 0.20.0' : 'Not installed' };
			state.offers[flatpakOffer.id] = { installed: true, version: 'b'.repeat(64), status: 'Installed Flatpak commit bbbbbbbbbbbb' };
			state.refresh();
			const cards = () => view.props.children.filter(child => child && child.key);
			const buttonsOf = card => findAll(card, node => node.type === 'button');
			assert.equal(cards().length, 6);
			assert.equal(view.$$typeof, tag);

			// Known-broken offers and conflicts with an installed offer cannot be installed.
			assert.equal(buttonsOf(cards()[1])[0].props.disabled, true);
			assert.match(textOf(cards()[1]), /Not available/);
			assert.equal(buttonsOf(cards()[2])[0].props.disabled, installed);
			assert.equal(/Conflicts with installed Offer io.github.example.first: same hotkey/.test(textOf(cards()[2])), installed);

			const clicked = buttonsOf(cards()[0]).at(installed ? 1 : 0);
			clicked.props.onClick();
			assert.equal(state.action, (installed ? 'uninstall:' : 'install:') + offer.id);
			assert.equal(state.offers[offer.id].busy, true);
			// Feedback is immediate and every action button is locked while one runs.
			assert.ok(cards().flatMap(buttonsOf).every(button => button.props.disabled));
			assert.equal(buttonsOf(cards()[0]).at(installed ? 1 : 0).props.children, 'Working\u2026');

			// Completing the action updates the mounted view without tab navigation.
			state.action = '';
			state.offers[offer.id] = { busy: false, installed: !installed, status: 'Completed' };
			state.refresh();
			assert.equal(buttonsOf(cards()[0])[0].props.children, installed ? 'Install' : 'Installed');

			const scriptPreviewButton = buttonsOf(cards()[3]).find(button => button.props.children === 'Show install script');
			assert.ok(scriptPreviewButton);
			scriptPreviewButton.props.onClick();
			assert.equal(state.action, 'show-script:' + scriptOffer.id);
			assert.equal(state.offers[scriptOffer.id].busy, true);
			state.action = '';
			state.offers[scriptOffer.id] = { busy: false, script: 'echo reviewed\\n' };
			state.refresh();
			assert.equal(findAll(cards()[3], node => node.type === 'pre').length, 1);
			assert.match(textOf(findAll(cards()[3], node => node.type === 'pre')[0]), /echo reviewed/);
			const flatpakButtons = buttonsOf(cards()[4]);
			assert.deepEqual(flatpakButtons.map(button => button.props.children), ['Installed', 'Uninstall', 'Update']);
			flatpakButtons[2].props.onClick();
			assert.equal(state.action, 'update:' + flatpakOffer.id);
			state.action = '';
			state.offers[flatpakOffer.id].busy = false;
			state.refresh();
			assert.equal(buttonsOf(cards()[5])[0].props.children, 'Start setup');
			cleanup();
		}
	});
	`
	command := exec.Command(node, "-e", script)
	command.Stdin = strings.NewReader(patchLibraryMemo)
	command.Env = append(os.Environ(), "FM_CHECK="+injectionCheck(), "FM_VERSION="+patchScriptVersion)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("embedded UI regression test failed: %v\n%s", err, output)
	}
}

func TestReadMessageExtendedLength(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := make([]byte, 130)
	for i := range payload {
		payload[i] = 'x'
	}
	go func() {
		_, _ = server.Write([]byte{0x82, 126, 0, byte(len(payload))})
		_, _ = server.Write(payload)
	}()
	ws := &webSocket{conn: client, read: bufio.NewReader(client)}
	got, err := ws.readMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("readMessage() did not preserve the extended-length payload")
	}
}
