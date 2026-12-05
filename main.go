package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

const (
	debugEndpoint            = "http://127.0.0.1:8080/json/list"
	targetTitle              = "SharedJSContext"
	pollInterval             = 3 * time.Second
	installDetectionInterval = 15 * time.Second
)

type app struct {
	store   *catalogStore
	steamOS string
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	stateDir, err := defaultStateDir()
	if err != nil {
		log.Fatalf("determine state directory: %v", err)
	}
	store, err := newCatalogStore(stateDir)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.LoadCache(); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("ignoring catalog cache: %v", err)
	}
	application := &app{store: store, steamOS: readSteamOSVersion("/etc/os-release")}
	log.Printf("SteamOS VERSION_ID %q", application.steamOS)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go store.RefreshLoop(ctx, log.Printf)
	if err := run(ctx, application); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(ctx context.Context, application *app) error {
	client := &http.Client{Timeout: 3 * time.Second}
	lastStatus := ""

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		target, err := findTarget(ctx, client)
		if err != nil {
			setStatus(&lastStatus, "waiting for Steam UI debugger", err)
			if !sleep(ctx, pollInterval) {
				return ctx.Err()
			}
			continue
		}

		conn, err := dialWebSocket(target.WebSocketDebuggerURL)
		if err != nil {
			setStatus(&lastStatus, "connecting to Steam UI debugger", err)
			if !sleep(ctx, pollInterval) {
				return ctx.Err()
			}
			continue
		}

		log.Printf("connected to Steam UI target %q", target.Title)
		err = monitorTarget(ctx, conn, &lastStatus, application)
		_ = conn.Close()
		if err != nil && !errors.Is(err, context.Canceled) {
			setStatus(&lastStatus, "Steam UI connection ended", err)
		}
		if !sleep(ctx, pollInterval) {
			return ctx.Err()
		}
	}
}

func setStatus(last *string, status string, err error) {
	if status == *last {
		return
	}
	*last = status
	if err == nil {
		log.Print(status)
	} else {
		log.Printf("%s: %v", status, err)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type debugTarget struct {
	Title                string `json:"title"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func findTarget(ctx context.Context, client *http.Client) (debugTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, debugEndpoint, nil)
	if err != nil {
		return debugTarget{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return debugTarget{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return debugTarget{}, fmt.Errorf("debug endpoint returned %s", resp.Status)
	}

	var targets []debugTarget
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&targets); err != nil {
		return debugTarget{}, fmt.Errorf("decode debugger target list: %w", err)
	}
	for _, target := range targets {
		if target.Title == targetTitle && target.WebSocketDebuggerURL != "" {
			return target, nil
		}
	}
	return debugTarget{}, errors.New("SharedJSContext target not found")
}

type cdpConn struct {
	ws       *webSocket
	nextID   int
	mu       sync.Mutex
	actionMu sync.Mutex

	runningMu    sync.Mutex
	runningOffer string
}

func (c *cdpConn) Close() error {
	return c.ws.Close()
}

func monitorTarget(ctx context.Context, conn *cdpConn, lastStatus *string, application *app) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	pushedGeneration := -1
	var lastDetection time.Time

	for {
		status, injected, err := conn.ensureInjected(ctx)
		if err != nil {
			return err
		}
		setStatus(lastStatus, status, nil)
		if injected {
			pushedGeneration = -1
		}
		if current, generation, _ := application.store.Snapshot(); injected || status == injectedStatus {
			if generation != pushedGeneration {
				if err := conn.pushCatalog(ctx, application); err != nil {
					log.Printf("push catalog to page: %v", err)
				} else {
					pushedGeneration = generation
					lastDetection = time.Now()
				}
			} else if time.Since(lastDetection) >= installDetectionInterval {
				if err := conn.refreshOfferStates(ctx, current, true); err != nil {
					log.Printf("refresh offer install detection: %v", err)
				} else {
					lastDetection = time.Now()
				}
			}
		}
		action, err := conn.takeOfferAction(ctx)
		if err != nil {
			return err
		}
		if action != "" {
			conn.startOfferAction(ctx, action, application)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

const injectedStatus = "FrameMarket tab is installed"

// ensureInjected reports whether the tab was injected during this call, so the caller can push fresh state.
func (c *cdpConn) ensureInjected(ctx context.Context) (string, bool, error) {
	// A target can navigate while its WebSocket remains open. The page-side
	// marker makes this a cheap check after the first successful injection.
	installedValue, err := c.evaluate(ctx, injectionCheck(), true)
	if err != nil {
		return "", false, err
	}
	if resultObject(installedValue.Value)["installed"] == true {
		return injectedStatus, false, nil
	}

	candidatesValue, err := c.evaluate(ctx, findCandidateChunks, true)
	if err != nil {
		return "", false, err
	}
	var candidates []any
	if err := json.Unmarshal(candidatesValue.Value, &candidates); err != nil {
		return "", false, fmt.Errorf("decode matching UI module URLs: %w", err)
	}
	if len(candidates) == 0 {
		return "waiting for Steam library module", false, nil
	}

	var candidateErr error
	for _, rawURL := range candidates {
		chunkURL, ok := rawURL.(string)
		if !ok {
			candidateErr = errors.New("matching UI module URL is not a string")
			continue
		}
		fn, err := c.evaluate(ctx, importFirstFunction(chunkURL), false)
		if err != nil {
			candidateErr = fmt.Errorf("import matching UI module: %w", err)
			continue
		}
		if fn.ObjectID == "" {
			candidateErr = errors.New("matching UI module exported no function")
			continue
		}

		moduleScope, err := c.findModuleScope(ctx, fn.ObjectID)
		if err != nil {
			candidateErr = fmt.Errorf("inspect matching UI module scope: %w", err)
			continue
		}
		if moduleScope == "" {
			candidateErr = errors.New("matching UI module has no module scope")
			continue
		}
		memoID, reactID, err := c.findLibraryMemo(ctx, moduleScope)
		if err != nil {
			candidateErr = fmt.Errorf("find library tabs component: %w", err)
			continue
		}
		if memoID == "" || reactID == "" {
			candidateErr = errors.New("library tabs component or React hooks were not found in module scope")
			continue
		}

		patch, err := c.patchMemo(ctx, memoID, reactID)
		if err != nil {
			return "", false, err
		}
		if patch["installed"] == true {
			return fmt.Sprintf("FrameMarket tab installed (mounted instances: %v)", patch["mounted"]), true, nil
		}
	}
	if candidateErr != nil {
		return "", false, candidateErr
	}
	return "waiting for FrameMarket library component", false, nil
}

func (c *cdpConn) findModuleScope(ctx context.Context, functionID string) (string, error) {
	props, err := c.getProperties(ctx, functionID)
	if err != nil {
		return "", err
	}
	var scopesID string
	for _, prop := range props.InternalProperties {
		if prop.Name == "[[Scopes]]" {
			scopesID = prop.Value.ObjectID
			break
		}
	}
	if scopesID == "" {
		return "", errors.New("exported function has no accessible scopes")
	}

	scopes, err := c.getProperties(ctx, scopesID)
	if err != nil {
		return "", err
	}
	for _, scope := range scopes.Result {
		if scope.Value.Description == "Module" {
			return scope.Value.ObjectID, nil
		}
	}
	return "", errors.New("module scope not found")
}

func (c *cdpConn) findLibraryMemo(ctx context.Context, moduleScope string) (string, string, error) {
	props, err := c.getProperties(ctx, moduleScope)
	if err != nil {
		return "", "", err
	}

	var objects []remoteObject
	for _, prop := range props.Result {
		if prop.Value.Type == "object" && prop.Value.ObjectID != "" {
			objects = append(objects, prop.Value)
		}
	}
	var memoID, reactID string
	for start := 0; start < len(objects); start += 250 {
		end := min(start+250, len(objects))
		batch := objects[start:end]
		args := make([]map[string]string, 0, len(batch))
		for _, object := range batch {
			args = append(args, map[string]string{"objectId": object.ObjectID})
		}
		params := map[string]any{
			"objectId":            batch[0].ObjectID,
			"functionDeclaration": memoMatcher,
			"arguments":           args,
			"returnByValue":       true,
		}
		response, err := c.call(ctx, "Runtime.callFunctionOn", params)
		if err != nil {
			return "", "", err
		}
		var values []struct {
			Memo  bool `json:"memo"`
			React bool `json:"react"`
		}
		returned := returnedObject(response.Result)
		if err := json.Unmarshal(returned.Value, &values); err != nil {
			return "", "", fmt.Errorf("decode library component matches: %w", err)
		}
		if len(values) != len(batch) {
			return "", "", errors.New("unexpected number of library component matches")
		}
		for i, found := range values {
			if found.Memo {
				memoID = batch[i].ObjectID
			}
			if found.React {
				reactID = batch[i].ObjectID
			}
		}
		if memoID != "" && reactID != "" {
			return memoID, reactID, nil
		}
	}
	return memoID, reactID, nil
}

func (c *cdpConn) patchMemo(ctx context.Context, memoID, reactID string) (map[string]any, error) {
	response, err := c.call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            memoID,
		"functionDeclaration": patchLibraryMemo,
		"arguments": []map[string]any{
			{"objectId": reactID},
			{"value": patchScriptVersion},
		},
		"returnByValue": true,
		"userGesture":   true,
	})
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(returnedObject(response.Result).Value, &result); err != nil {
		return nil, fmt.Errorf("decode patch result: %w", err)
	}
	return result, nil
}

type propertiesResponse struct {
	Result             []property `json:"result"`
	InternalProperties []property `json:"internalProperties"`
}

type property struct {
	Name  string       `json:"name"`
	Value remoteObject `json:"value"`
}

type remoteObject struct {
	Type        string          `json:"type"`
	Description string          `json:"description"`
	ObjectID    string          `json:"objectId"`
	Value       json.RawMessage `json:"value"`
}

func (c *cdpConn) getProperties(ctx context.Context, objectID string) (propertiesResponse, error) {
	response, err := c.call(ctx, "Runtime.getProperties", map[string]any{
		"objectId": objectID, "ownProperties": true, "generatePreview": false,
	})
	if err != nil {
		return propertiesResponse{}, err
	}
	var props propertiesResponse
	if err := json.Unmarshal(response.Result, &props); err != nil {
		return propertiesResponse{}, err
	}
	return props, nil
}

type cdpResponse struct {
	ID     int             `json:"id"`
	Error  *cdpError       `json:"error"`
	Result json.RawMessage `json:"result"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *cdpConn) evaluate(ctx context.Context, expression string, returnByValue bool) (remoteObject, error) {
	response, err := c.call(ctx, "Runtime.evaluate", map[string]any{
		"expression": expression, "awaitPromise": true,
		"returnByValue": returnByValue, "userGesture": true,
	})
	if err != nil {
		return remoteObject{}, err
	}
	var result struct {
		Result           remoteObject    `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return remoteObject{}, err
	}
	if len(result.ExceptionDetails) > 0 && string(result.ExceptionDetails) != "null" {
		return remoteObject{}, fmt.Errorf("JavaScript evaluation failed: %s", result.ExceptionDetails)
	}
	return result.Result, nil
}

func (c *cdpConn) call(ctx context.Context, method string, params map[string]any) (cdpResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	id := c.nextID
	if err := c.ws.writeJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return cdpResponse{}, err
	}

	for {
		if deadline, ok := ctx.Deadline(); ok {
			_ = c.ws.conn.SetReadDeadline(deadline)
		} else {
			_ = c.ws.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		}
		data, err := c.ws.readMessage()
		if err != nil {
			return cdpResponse{}, err
		}
		var response cdpResponse
		if err := json.Unmarshal(data, &response); err != nil {
			continue
		}
		if response.ID != id {
			continue
		}
		if response.Error != nil {
			return cdpResponse{}, fmt.Errorf("CDP %s: %s", method, response.Error.Message)
		}
		return response, nil
	}
}

func resultObject(raw json.RawMessage) map[string]any {
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	return result
}

func returnedObject(raw json.RawMessage) remoteObject {
	var envelope struct {
		Result remoteObject `json:"result"`
	}
	_ = json.Unmarshal(raw, &envelope)
	return envelope.Result
}

const findCandidateChunks = `(() => {
	const origin = location.origin;
	const urls = [...new Set(performance.getEntriesByType('resource')
		.map(entry => entry.name)
		.filter(name => {
			try {
				const parsed = new URL(name);
				return parsed.origin === origin && parsed.pathname.endsWith('.js');
			} catch { return false; }
		}))];
	return Promise.all(urls.map(async url => {
		try {
			const response = await fetch(url, { cache: 'force-cache' });
			if (!response.ok) return null;
			const source = await response.text();
			return source.includes('rgTabs') && source.includes('SetLastLibraryTab') ? url : null;
		} catch { return null; }
	})).then(matches => matches.filter(Boolean));
})()`

func importFirstFunction(chunkURL string) string {
	quoted, _ := json.Marshal(chunkURL)
	return `(async () => {
		const module = await import(` + string(quoted) + `);
		return Object.values(module).find(value => typeof value === 'function') || null;
	})()`
}

const memoMatcher = `function (...values) {
	const memo = Symbol.for('react.memo');
	return values.map(value => {
		const result = { memo: false, react: !!(value
			&& typeof value.useState === 'function'
			&& typeof value.useEffect === 'function'
			&& typeof value.createElement === 'function') };
		if (value && value.$$typeof === memo && typeof value.type === 'function') {
			const source = Function.prototype.toString.call(value.type);
			result.memo = source.includes('rgTabs') && source.includes('SetLastLibraryTab');
		}
		return result;
	});
}`

// patchScriptVersion changes whenever the injected script changes, so a running
// Steam UI that still has an older script gets it replaced after a service update.
var patchScriptVersion = func() string {
	sum := sha256.Sum256([]byte(patchLibraryMemo))
	return hex.EncodeToString(sum[:6])
}()

// injectionCheck reports whether the current script is active. An older script is
// removed first, because its wrapper hides the source text used to find Steam's tabs component.
func injectionCheck() string {
	return `(() => {
		const state = window.__FrameMarketPrototype;
		if (!state) return {installed: false};
		if (state.scriptVersion === '` + patchScriptVersion + `') return {installed: true};
		if (state.memo && state.original) state.memo.type = state.original;
		for (const fiber of state.fibers || []) {
			fiber.type = state.original;
			if (fiber.alternate) fiber.alternate.type = state.original;
		}
		delete window.__FrameMarketPrototype;
		return {installed: false, removed: true};
	})()`
}

const patchLibraryMemo = `function (React, scriptVersion) {
	const memo = this;
	if (window.__FrameMarketPrototype) return { installed: true, mounted: 0, already: true };
	const original = memo.type;
	// React 19 uses a different element marker than older versions, so copy it
	// from an element Steam's own React created instead of hard-coding it.
	let elementTag = null;
	const makeElement = (type, props, ...children) => {
		const { key = null, ...rest } = props || {};
		return {
			$$typeof: elementTag, type, key, ref: null,
			props: { ...rest, children: children.length > 1 ? children : children[0] },
			_owner: null, _store: {},
		};
	};
	const text = (style, value) => makeElement('div', { style }, value);
	const buttonStyle = {
		padding: '12px 24px', marginRight: '12px', borderRadius: '4px',
		border: '1px solid #8b929a', color: '#f5f5f5',
		background: '#3d4450', fontSize: '18px', fontWeight: 600,
	};
	const stageLabel = stage => stage === 'rc' ? 'RC' : stage.charAt(0).toUpperCase() + stage.slice(1);
	const archLabel = arch => arch === 'aarch64' ? 'ARM64' : arch.toUpperCase();
	const listeners = new Set();

	function renderOffer(state, page, offer, anyBusy) {
		const offerState = state.offers[offer.id] || {};
		const request = kind => {
			if (anyBusy || state.action) return;
			state.action = kind + ':' + offer.id;
			state.offers[offer.id] = { ...offerState, busy: true,
				status: kind === 'install' ? 'Starting the pinned ' + offer.version + ' installer...'
					: kind === 'show-script' ? 'Loading and verifying the pinned install script...'
					: kind === 'update' ? 'Applying the pinned update...'
					: 'Starting uninstall...' };
			if (typeof state.refresh === 'function') state.refresh();
		};
		const nameOf = id => (page.offers.find(item => item.id === id) || { name: id }).name;
		const conflict = (offer.conflicts || []).find(item => (state.offers[item.id] || {}).installed);
		const blockedReason = offer.badge.blocked ? offer.badge.label
			: conflict ? 'Conflicts with installed ' + nameOf(conflict.id) + (conflict.reason ? ': ' + conflict.reason : '')
			: '';
		const installExplanation = offer.install.steps
			&& offer.install.steps.map(step => step.explain).filter(Boolean).join(' ');
		const canUninstall = (offer.actions && offer.actions.uninstall
			&& offer.actions.uninstall.steps && offer.actions.uninstall.steps.length)
			|| offer.install.method === 'flatpak';
		const canUpdate = offer.install.method === 'flatpak' && offerState.installed
			&& offer.install.commit && offerState.version !== offer.install.commit
			&& !offer.badge.blocked;
		const commit = offer.install.method === 'flatpak' && offer.install.commit
			? ' · Flatpak commit ' + offer.install.commit.slice(0, 12)
			: offer.source.commit ? ' · commit ' + offer.source.commit.slice(0, 12) : '';
		const installLabel = offerState.busy && !offerState.installed ? 'Working…'
			: offerState.installed ? 'Installed' : blockedReason ? 'Not available'
			: offer.install.method === 'wizard' ? 'Start setup' : 'Install';
		return makeElement('div', {
			key: offer.id,
			style: { padding: '20px 24px', marginBottom: '16px', borderRadius: '6px', background: 'rgba(255, 255, 255, 0.05)' },
		},
			text({ fontSize: '28px', fontWeight: 700, marginBottom: '8px' }, offer.name),
			text({ fontSize: '18px', opacity: 0.9, marginBottom: '12px' }, offer.summary),
			text({ fontSize: '15px', opacity: 0.75, marginBottom: offer.badge.hint ? '4px' : '12px' },
				offer.version + ' · ' + stageLabel(offer.stage) + ' · ' + archLabel(offer.arch) + ' · ' + offer.badge.label + commit),
			offer.badge.hint ? text({ fontSize: '14px', opacity: 0.6, marginBottom: '12px' }, offer.badge.hint) : null,
			offer.replaced_by ? text({ fontSize: '15px', color: '#e8b04b', marginBottom: '8px' },
				'Replaced by ' + nameOf(offer.replaced_by.id) + (offer.replaced_by.reason ? ': ' + offer.replaced_by.reason : '')) : null,
			blockedReason ? text({ fontSize: '15px', color: '#e8b04b', marginBottom: '8px' }, blockedReason) : null,
			text({ fontSize: '16px', marginBottom: '8px' }, offerState.status || 'Checking installation...'),
			text({ fontSize: '14px', opacity: 0.75, marginBottom: '16px' }, installExplanation || offer.description),
			offer.install.method === 'script' ? makeElement('button', {
				style: buttonStyle, disabled: anyBusy,
				onClick: () => request('show-script'),
			}, 'Show install script') : null,
			offerState.script ? makeElement('pre', {
				style: { whiteSpace: 'pre-wrap', overflow: 'auto', maxHeight: '360px', padding: '12px', background: 'rgba(0, 0, 0, 0.35)', fontSize: '13px' },
			}, offerState.script) : null,
			makeElement('div', { style: { display: 'flex', alignItems: 'center' } },
				makeElement('button', {
					style: buttonStyle,
					disabled: anyBusy || !!offerState.installed || !!blockedReason,
					onClick: () => request('install'),
				}, installLabel),
				offerState.installed && canUninstall ? makeElement('button', {
					style: buttonStyle, disabled: anyBusy,
					onClick: () => request('uninstall'),
				}, offerState.busy ? 'Working…' : 'Uninstall') : null,
				canUpdate ? makeElement('button', {
					style: buttonStyle, disabled: anyBusy,
					onClick: () => request('update'),
				}, offerState.busy ? 'Working…' : 'Update') : null,
				makeElement('a', {
					href: offer.homepage,
					target: '_blank', rel: 'noopener noreferrer',
					style: { color: '#66c0f4', fontSize: '16px' },
				}, 'Project and release notes')));
	}

	function MarketContent() {
		const [, update] = React.useState(0);
		React.useEffect(() => {
			const refresh = () => update(value => value + 1);
			listeners.add(refresh);
			return () => listeners.delete(refresh);
		}, []);
		const state = window.__FrameMarketPrototype || { offers: {} };
		const page = state.catalog;
		const container = (...children) => makeElement('div', {
			style: { padding: '32px 2.8vw', color: '#dcdedf' },
		}, ...children);
		if (!page || !page.offers.length) {
			return container(
				text({ fontSize: '32px', fontWeight: 700, marginBottom: '12px' }, 'FrameMarket'),
				text({ fontSize: '18px', opacity: 0.8 }, !page ? 'Loading catalog…'
					: page.sequence ? 'The catalog has no offers yet.' : page.status));
		}
		const anyBusy = !!state.action || Object.values(state.offers).some(item => item && item.busy);
		return container(
			...page.offers.map(offer => renderOffer(state, page, offer, anyBusy)),
			text({ fontSize: '13px', opacity: 0.5 }, page.status));
	}
	const isTabsElement = element => element && element.props
		&& Array.isArray(element.props.tabs)
		&& typeof element.props.onShowTab === 'function';
	const rebuild = (element, props) => {
		if (!element || typeof element !== 'object' || !element.props) return element;
		if (isTabsElement(element)) {
			const content = makeElement(MarketContent, {});
			const tab = { id: 'FrameMarket', title: 'FrameMarket', content };
			const active = props.tab === 'FrameMarket';
			return { ...element, props: {
				...element.props,
				tabs: [...element.props.tabs.filter(item => item.id !== 'FrameMarket'), tab],
				activeTab: active ? 'FrameMarket' : element.props.activeTab,
				belowHeaderTabsContent: active ? null : element.props.belowHeaderTabsContent,
			} };
		}
		const children = element.props.children;
		if (Array.isArray(children)) {
			const next = children.map(child => rebuild(child, props));
			return next.some((child, index) => child !== children[index])
				? { ...element, props: { ...element.props, children: next } } : element;
		}
		if (children && typeof children === 'object') {
			const next = rebuild(children, props);
			return next !== children
				? { ...element, props: { ...element.props, children: next } } : element;
		}
		return element;
	};
	const wrapped = function (props) {
		const result = original.call(this, props);
		try {
			if (!result || typeof result.$$typeof !== 'symbol') return result;
			elementTag = result.$$typeof;
			return rebuild(result, props);
		}
		catch (error) {
			console.error('[FrameMarket] tab patch failed; using original view', error);
			return result;
		}
	};
	memo.type = wrapped;

	const fibers = [];
	for (const element of document.querySelectorAll('*')) {
		for (const key of Object.keys(element)) {
			if (!key.startsWith('__reactContainer$')) continue;
			const stack = [element[key]];
			while (stack.length) {
				const fiber = stack.pop();
				if (!fiber) continue;
				if (fiber.elementType === memo || fiber.type === original) {
					fibers.push(fiber);
					fiber.type = wrapped;
					if (fiber.alternate) fiber.alternate.type = wrapped;
				}
				if (fiber.sibling) stack.push(fiber.sibling);
				if (fiber.child) stack.push(fiber.child);
			}
		}
	}
	window.__FrameMarketPrototype = {
		scriptVersion, memo, original, wrapped, fibers, catalog: null, offers: {}, action: '',
		refresh: () => listeners.forEach(refresh => refresh()),
	};
	for (const fiber of fibers) {
		const props = fiber.memoizedProps;
		if (props && typeof props.onShowTab === 'function' && props.tab) {
			props.onShowTab(props.tab);
			break;
		}
	}
	return { installed: true, mounted: fibers.length };
}`

type webSocket struct {
	conn net.Conn
	read *bufio.Reader
	mu   sync.Mutex
}

func dialWebSocket(endpoint string) (*cdpConn, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "ws" || (parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "::1") {
		return nil, fmt.Errorf("refusing non-local debugger WebSocket %q", endpoint)
	}
	port := parsed.Port()
	if port == "" {
		port = "80"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 3*time.Second)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ws := &webSocket{conn: conn, read: bufio.NewReader(conn)}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := parsed.RequestURI()
	if path == "" {
		path = "/"
	}
	request := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: 127.0.0.1:%s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, port, key)
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, err
	}
	response, err := http.ReadResponse(ws.read, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	expected := base64.StdEncoding.EncodeToString(sha1Bytes(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if response.StatusCode != http.StatusSwitchingProtocols || response.Header.Get("Sec-WebSocket-Accept") != expected {
		_ = conn.Close()
		return nil, fmt.Errorf("WebSocket handshake failed: %s", response.Status)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &cdpConn{ws: ws}, nil
}

func sha1Bytes(value string) []byte {
	sum := sha1.Sum([]byte(value))
	return sum[:]
}

func (w *webSocket) Close() error {
	return w.conn.Close()
}

func (w *webSocket) writeJSON(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return w.writeFrame(0x1, data)
}

func (w *webSocket) writeFrame(opcode byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var frame []byte
	frame = append(frame, 0x80|opcode)
	switch {
	case len(payload) < 126:
		frame = append(frame, 0x80|byte(len(payload)))
	case uint64(len(payload)) <= 65535:
		frame = append(frame, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		frame = append(frame, 0x80|127)
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(payload)))
		frame = append(frame, size[:]...)
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	frame = append(frame, mask...)
	start := len(frame)
	frame = append(frame, payload...)
	for i := range payload {
		frame[start+i] ^= mask[i%4]
	}
	for len(frame) > 0 {
		n, err := w.conn.Write(frame)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	return nil
}

func (w *webSocket) readMessage() ([]byte, error) {
	var message []byte
	for {
		header := make([]byte, 2)
		if _, err := io.ReadFull(w.read, header); err != nil {
			return nil, err
		}
		opcode := header[0] & 0x0f
		masked := header[1]&0x80 != 0
		length := uint64(header[1] & 0x7f)
		if length == 126 {
			var extended [2]byte
			if _, err := io.ReadFull(w.read, extended[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(extended[:]))
		} else if length == 127 {
			var extended [8]byte
			if _, err := io.ReadFull(w.read, extended[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(extended[:])
		}
		if length > 16<<20 {
			return nil, fmt.Errorf("WebSocket message too large: %d bytes", length)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.read, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, int(length))
		if _, err := io.ReadFull(w.read, payload); err != nil {
			return nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}

		switch opcode {
		case 0x8:
			return nil, io.EOF
		case 0x9:
			if err := w.writeFrame(0xA, payload); err != nil {
				return nil, err
			}
			continue
		case 0xA:
			continue
		case 0x1, 0x2:
			message = append(message, payload...)
			if header[0]&0x80 != 0 {
				return message, nil
			}
		case 0x0:
			message = append(message, payload...)
			if header[0]&0x80 != 0 {
				return message, nil
			}
		default:
			return nil, fmt.Errorf("unsupported WebSocket opcode %d", opcode)
		}
	}
}
