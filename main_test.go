package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CryoRig/FrameMarket/internal/catalog"
)

func TestMonitorTargetRefreshesExternalInstallation(t *testing.T) {
	detectPath := filepath.Join(t.TempDir(), "installed-app")
	application := &app{store: &catalogStore{current: &catalog.Catalog{
		Offers: []catalog.Offer{{
			ID:     "io.github.example.external",
			Detect: catalog.Detect{Type: "file", Path: detectPath},
		}},
	}}}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	conn := &cdpConn{ws: &webSocket{conn: client, read: bufio.NewReader(client)}}
	peer := &webSocket{conn: server, read: bufio.NewReader(server)}
	type offerState struct {
		Installed bool   `json:"installed"`
		Status    string `json:"status"`
	}
	states := make(chan offerState, 4)
	serverErrors := make(chan error, 1)
	go func() {
		for {
			data, err := peer.readMessage()
			if err != nil {
				serverErrors <- err
				return
			}
			var request struct {
				ID     int `json:"id"`
				Params struct {
					Expression string `json:"expression"`
				} `json:"params"`
			}
			if err := json.Unmarshal(data, &request); err != nil {
				serverErrors <- err
				return
			}
			expression := request.Params.Expression
			var value any = true
			var update *offerState
			switch {
			case expression == injectionCheck():
				value = map[string]bool{"installed": true}
			case strings.Contains(expression, "const action = state.action"):
				value = ""
			case strings.Contains(expression, "state.offers["):
				_, assignment, ok := strings.Cut(expression, "const next = ")
				if !ok {
					serverErrors <- errors.New("missing offer-state assignment")
					return
				}
				stateJSON, _, _ := strings.Cut(assignment, ";")
				update = &offerState{}
				if err := json.Unmarshal([]byte(stateJSON), update); err != nil {
					serverErrors <- err
					return
				}
			}
			if err := peer.writeJSON(map[string]any{
				"id":     request.ID,
				"result": map[string]any{"result": map[string]any{"value": value}},
			}); err != nil {
				serverErrors <- err
				return
			}
			if update != nil {
				states <- *update
			}
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		status := ""
		done <- monitorTarget(ctx, conn, &status, application)
	}()
	waitForState := func(installed bool) {
		t.Helper()
		timer := time.NewTimer(installDetectionInterval + 2*pollInterval)
		defer timer.Stop()
		for {
			select {
			case state := <-states:
				if state.Installed == installed {
					want := "Not installed"
					if installed {
						want = "Installed"
					}
					if state.Status != want {
						t.Fatalf("status = %q, want %q", state.Status, want)
					}
					return
				}
			case err := <-serverErrors:
				t.Fatalf("fake CDP server: %v", err)
			case err := <-done:
				t.Fatalf("monitor ended before state refresh: %v", err)
			case <-timer.C:
				t.Fatalf("external installed=%v was not reflected within %s", installed, installDetectionInterval+2*pollInterval)
			}
		}
	}
	waitForState(false)
	if err := os.WriteFile(detectPath, []byte("app"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForState(true)
	if err := os.Remove(detectPath); err != nil {
		t.Fatal(err)
	}
	waitForState(false)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("monitor shutdown: %v", err)
	}
}

func TestInstallDetectionPreservesBusyAndActionFeedback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise offer-state updates")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	conn := &cdpConn{ws: &webSocket{conn: client, read: bufio.NewReader(client)}}
	peer := &webSocket{conn: server, read: bufio.NewReader(server)}
	expressions := make(chan string, 1)
	go func() {
		defer server.Close()
		data, err := peer.readMessage()
		if err != nil {
			return
		}
		var request struct {
			ID     int `json:"id"`
			Params struct {
				Expression string `json:"expression"`
			} `json:"params"`
		}
		if json.Unmarshal(data, &request) != nil {
			return
		}
		expressions <- request.Params.Expression
		_ = peer.writeJSON(map[string]any{
			"id":     request.ID,
			"result": map[string]any{"result": map[string]any{"value": true}},
		})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.writeOfferState(ctx, "app", map[string]any{
		"installed": true, "version": "0.20.0", "busy": false,
		"status": "Installed 0.20.0", "detectionError": false,
	}, true); err != nil {
		t.Fatal(err)
	}
	script := `
		const assert = require('node:assert/strict');
		const vm = require('node:vm');
		for (const [previous, changed] of [
			[{installed: true, version: '0.20.0', status: 'Action failed: test', script: 'preview'}, false],
			[{installed: false, version: '', busy: true, status: 'Installing'}, false],
			[{installed: false, version: '', status: 'Not installed', script: 'preview'}, true],
			[{installed: true, version: '0.20.0', detectionError: true, status: 'Install detection failed: test'}, true],
		]) {
			let refreshes = 0;
			const state = {offers: {app: previous}, refresh() { refreshes++; }};
			assert.equal(vm.runInNewContext(process.env.FM_STATE_EXPRESSION,
				{window: {__FrameMarketPrototype: state}}), true);
			assert.equal(refreshes, changed ? 1 : 0);
			if (!changed) assert.equal(state.offers.app, previous);
			else {
				assert.equal(state.offers.app.installed, true);
				assert.equal(state.offers.app.status, 'Installed 0.20.0');
				assert.equal(state.offers.app.detectionError, false);
				assert.equal(state.offers.app.script, previous.script);
			}
		}
	`
	command := exec.Command(node, "-e", script)
	command.Env = append(os.Environ(), "FM_STATE_EXPRESSION="+<-expressions)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("offer detection state regression: %v\n%s", err, output)
	}
}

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
