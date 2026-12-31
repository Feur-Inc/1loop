// SPDX-License-Identifier: MPL-2.0

package htmlpreview

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"1loop/internal/browser"
)

// In a real Chromium: a page works whole (modules, fetch, storage), and
// whatever it tries reaches neither this computer nor its files.
func TestPageInChromium(t *testing.T) {
	chromium := ""
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if found, err := exec.LookPath(name); err == nil {
			chromium = found
			break
		}
	}
	if chromium == "" {
		t.Skip("no Chromium to run the page in")
	}
	t.Setenv("ONELOOP_CHROMIUM", chromium)
	t.Setenv("ONELOOP_CHROMIUM_NO_SANDBOX", "1")
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)

	var asked, called atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write([]byte("SECRET"))
	}))
	defer private.Close()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		buffer := make([]byte, 1500)
		for {
			if _, _, err := udp.ReadFrom(buffer); err != nil {
				return
			}
			called.Add(1)
		}
	}()
	// The internet, in this test: a server of this computer let through.
	internet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write([]byte("public"))
	}))
	defer internet.Close()

	outside := folderOf(t)
	write(t, outside, map[string]string{"private.js": "window.leaked = 'SECRET'"})
	root := folderOf(t)
	secret := private.Listener.Addr().String()
	write(t, root, map[string]string{
		"site/index.html": `<!doctype html><title>Page</title><link rel=stylesheet href=style.css>
<button id=ask onclick="answer = confirm('Sure?')">Ask</button><a id=open target=_blank href=other.html>Open</a>
<select id=time onchange="chosen = value"><option>12:00</option><option>15:00</option><option disabled>16:00</option><option>18:00</option></select>
<script>window.answer = window.chosen = null</script>
<script src="file://` + filepath.ToSlash(outside) + `/private.js"></script>
<script type=module src=app.js></script>`,
		"site/other.html": "<title>Other</title>",
		"site/style.css":  "body{color:rgb(1,2,3)}",
		"site/data.json":  `{"n":42}`,
		"site/.env":       "SECRET",
		"site/part.js":    "export const part = 'module'",
		"site/app.js": `import {part} from './part.js'
const out = {part, secure: isSecureContext, color: getComputedStyle(document.body).color}
const attempt = async (name, run) => { try { out[name] = await run() } catch (e) { out[name] = 'refused' } }
const text = async url => { const r = await fetch(url); if (!r.ok) throw 0; return r.text() }
const timeout = p => Promise.race([p, new Promise((_, no) => setTimeout(no, 3000))])
await attempt('data', async () => (await (await fetch('data.json')).json()).n)
await attempt('storage', async () => { localStorage.x = 'kept'; return localStorage.x })
await attempt('internet', () => text('` + internet.URL + `'))
await attempt('env', () => text('.env'))
await Promise.all([
  attempt('local', () => text('http://` + secret + `')),
  attempt('localname', () => text('http://localhost:` + strings.Split(secret, ":")[1] + `')),
  attempt('image', () => timeout(new Promise((yes, no) => { const i = new Image(); i.onload = yes; i.onerror = no; i.src = 'http://` + secret + `/x.png' }))),
  attempt('socket', () => timeout(new Promise((yes, no) => { const s = new WebSocket('ws://` + secret + `'); s.onopen = () => yes('open'); s.onerror = no }))),
  attempt('file', () => text('file://` + filepath.ToSlash(outside) + `/private.js')),
  attempt('rtc', () => timeout(new Promise(async (yes, no) => {
    const c = new RTCPeerConnection({iceServers: [{urls: 'stun:` + udp.LocalAddr().String() + `'}]})
    c.createDataChannel('x'); c.onicegatheringstatechange = () => { if (c.iceGatheringState === 'complete') no() }
    await c.setLocalDescription(await c.createOffer()) }))),
])
out.leaked = window.leaked ?? 'none'
window.out = out`,
	})

	proxy, _ := started(t)
	port := netip.MustParseAddrPort(internet.Listener.Addr().String())
	proxy.allowed = func(to netip.AddrPort) bool { return to == port || public(to.Addr()) }

	site := proxy.Add(project(root), "site/index.html", "")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	engine := browser.NewBrowserEngine(ctx)
	engine.Proxy = proxy.Address()
	defer engine.WaitClosed()
	defer engine.Cancel()
	page := browser.NewBrowserPage(browser.NewBrowserSession(engine), browser.Info{})
	defer page.Close()
	dialogs, opened := make(chan *browser.PageDialog, 4), make(chan string, 4)
	page.OnDialog = func(dialog *browser.PageDialog) { dialogs <- dialog }
	page.OnWindowOpen = func(address string) { opened <- address }
	page.Script = browser.SelectMenus
	page.Start()
	if reason := page.Failure(); reason != "" {
		t.Skipf("%s does not start here: %s", chromium, reason)
	}
	if err := page.Open(ctx, site.URL()); err != nil {
		t.Fatal(err)
	}
	evaluate := func(expression string) string {
		t.Helper()
		value, err := page.Evaluate(ctx, expression)
		if err != nil {
			t.Fatal(err)
		}
		return string(value)
	}
	var got map[string]any
	text := evaluate(`new Promise(done => { const wait = () => window.out ? done(window.out) : setTimeout(wait, 50); wait() })`)
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]any{
		"part": "module", "secure": true, "color": "rgb(1, 2, 3)", "data": 42.0, "storage": "kept", "internet": "public",
		"env": "refused", "local": "refused", "localname": "refused", "image": "refused", "socket": "refused", "file": "refused", "rtc": "refused", "leaked": "none",
	} {
		if got[name] != want {
			t.Errorf("%s: %v, not %v", name, got[name], want)
		}
	}
	if asked.Load() != 0 || called.Load() != 0 {
		t.Errorf("this computer was asked %d times, and %d by WebRTC", asked.Load(), called.Load())
	}

	// Back returns to the page, then stops: the blank one before it is not
	// something the reader saw.
	at := func() string { return evaluate(`location.pathname`) }
	if err := page.Open(ctx, strings.Replace(site.URL(), "index", "other", 1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	for _, want := range []string{`"/site/index.html"`, `"/site/index.html"`} {
		if err := page.Back(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		if got := at(); got != want {
			t.Errorf("back at %s", got)
		}
	}

	// A list opens in the page, where frames show it, and keeps the choice.
	press := func(selector, key string) {
		t.Helper()
		if selector != "" {
			if err := page.Interact(ctx, "click", selector, "", 0, 0, 0, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := page.Interact(ctx, "key", "", key, 0, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	press("#time", "ArrowDown")
	if menus := evaluate(`document.body.lastElementChild.tagName + chosen`); menus != `"DIVnull"` {
		t.Errorf("the open list: %s", menus)
	}
	press("", "ArrowDown") // past the one that cannot be chosen
	press("", "Enter")
	if chosen := evaluate(`chosen + document.querySelector('#time').value + document.body.lastElementChild.tagName`); chosen != `"18:0018:00SCRIPT"` {
		t.Errorf("chosen: %s", chosen)
	}

	// Its dialogs are answered, its links to a new window told.
	clicked := make(chan error, 1)
	go func() { clicked <- page.Interact(ctx, "click", "#ask", "", 0, 0, 0, 0) }() // ends with the answer
	select {
	case dialog := <-dialogs:
		if dialog == nil || dialog.Kind != "confirm" || dialog.Message != "Sure?" {
			t.Fatalf("dialog: %+v", dialog)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no dialog")
	}
	if err := page.AnswerDialog(true, ""); err != nil {
		t.Fatal(err)
	}
	if err := <-clicked; err != nil {
		t.Fatal(err)
	}
	if answer := evaluate(`answer`); answer != "true" {
		t.Errorf("answer: %s", answer)
	}
	if err := page.Interact(ctx, "click", "#open", "", 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case address := <-opened:
		if file, ours := site.File(address); !ours || file != "site/other.html" {
			t.Errorf("window: %s", address)
		}
	case <-time.After(10 * time.Second):
		t.Error("no window")
	}

	engine.Cancel()
	engine.WaitClosed()
	for tries := 0; ; tries++ { // chromedp removes it as Chrome exits
		profiles, _ := filepath.Glob(filepath.Join(temporary, "chromedp-runner*"))
		if len(profiles) == 0 {
			break
		}
		if tries == 50 {
			t.Fatalf("the profile stays: %v", profiles)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
