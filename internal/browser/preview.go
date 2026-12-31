// SPDX-License-Identifier: MPL-2.0

package browser

// What a page shown to be used by the reader needs besides Browser Use's
// (ui/html_preview.go): its dialogs answered, its windows closed.

import (
	"context"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// PageDialog is an alert, a confirm or a prompt of the page, which stands
// still until AnswerDialog.
type PageDialog struct {
	Kind    string // "alert", "confirm" or "prompt"
	Message string
	Default string // the prompt's suggested answer
}

// onBrowser runs a command on the browser itself, not on a tab.
func onBrowser(action chromedp.Action) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		return action.Do(cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Browser))
	})
}

func (browser *Page) dialogOpened(event *page.EventJavascriptDialogOpening) {
	if browser.OnDialog == nil {
		return
	}
	if event.Type == page.DialogTypeBeforeunload { // the reader asked to reload or leave
		go browser.AnswerDialog(true, "")
		return
	}
	browser.OnDialog(&PageDialog{Kind: string(event.Type), Message: event.Message, Default: event.DefaultPrompt})
}

// AnswerDialog closes the page's dialog. It does not wait for the page's
// other commands, which may be waiting for this one.
func (browser *Page) AnswerDialog(accept bool, text string) error {
	ctx := browser.context()
	if ctx == nil {
		return nil
	}
	return chromedp.Run(ctx, page.HandleJavaScriptDialog(accept).WithPromptText(text))
}

// CloseTarget closes a window the page opened.
func (browser *Page) CloseTarget(id target.ID) error {
	ctx := browser.context()
	if ctx == nil {
		return nil
	}
	return chromedp.Run(ctx, onBrowser(target.CloseTarget(id)))
}

// Open goes to an address without waiting for the page to be whole: one
// slow file of a page must not hold back what the reader does.
func (browser *Page) Open(ctx context.Context, address string) error {
	return browser.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		_, _, _, err := page.Navigate(address).Do(ctx)
		return err
	}))
}

// Back goes to the page before, if the reader saw one: not to the blank
// page every tab starts with.
func (browser *Page) Back(ctx context.Context) error {
	return browser.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		at, entries, err := page.GetNavigationHistory().Do(ctx)
		if err != nil || at < 1 || int(at) >= len(entries) || entries[at-1].URL == "about:blank" {
			return err
		}
		return page.NavigateToHistoryEntry(entries[at-1].ID).Do(ctx)
	}))
}

// Failure is why the page's browser did not start, "" when it did or has
// yet to.
func (browser *Page) Failure() string {
	info := browser.Snapshot()
	if info.Error == "" || browser.context() != nil {
		return ""
	}
	return info.Error
}

// Retry lets a browser that failed to start try again for the next page.
func (engine *Engine) Retry() {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.err != nil {
		engine.stopLocked()
	}
}

// SelectMenus draws the menu of a page's <select> in the page. Chrome opens
// it in a window of its own, which no frame of the page shows: a click on a
// list seemed to do nothing. A page that handles the click itself keeps it.
const SelectMenus = `(() => {
let menu = null
const close = () => { if (menu) { menu.host.remove(); menu = null } }
const mark = i => {
	menu.at = i
	menu.rows.forEach(row => row.element.classList.toggle('on', row.index === i))
	menu.rows.find(row => row.index === i)?.element.scrollIntoView({block: 'nearest'})
}
const choose = i => {
	const select = menu.select, changed = select.selectedIndex !== i
	close()
	if (!changed) return
	select.selectedIndex = i
	select.dispatchEvent(new Event('input', {bubbles: true, composed: true}))
	select.dispatchEvent(new Event('change', {bubbles: true}))
}
const step = by => {
	const free = menu.rows.filter(row => !row.off), at = free.findIndex(row => row.index === menu.at)
	if (free.length) mark(free[Math.max(0, Math.min(free.length - 1, at < 0 ? 0 : at + by))].index)
}
const open = select => {
	close()
	const host = document.createElement('div'), root = host.attachShadow({mode: 'closed'})
	host.setAttribute('style', 'all:initial')
	const style = document.createElement('style')
	style.textContent = 'div{box-sizing:border-box}.menu{position:fixed;inset:auto;margin:0;padding:4px;border:1px solid #8886;border-radius:6px;background:Canvas;color:CanvasText;box-shadow:0 6px 20px #0005;overflow:auto;font:14px system-ui,sans-serif}' +
		'.row{padding:4px 10px;border-radius:4px;white-space:nowrap;cursor:default;min-height:1.6em}.in{padding-left:22px}.head{font-weight:600}.off{opacity:.5}.on{background:#1a73e8;color:#fff}'
	const list = document.createElement('div')
	list.className = 'menu'
	list.popover = 'manual'
	const rows = []
	const add = (text, kind) => { const row = document.createElement('div'); row.className = 'row ' + kind; row.textContent = text; list.append(row); return row }
	let group = null
	for (const option of select.options) {
		const inside = option.parentElement instanceof HTMLOptGroupElement ? option.parentElement : null
		if (inside && inside !== group) add(inside.label, 'head')
		group = inside
		if (option.hidden || getComputedStyle(option).display === 'none') continue
		const off = option.disabled || !!inside?.disabled
		const element = add(option.label, (inside ? 'in ' : '') + (off ? 'off' : ''))
		rows.push({element, index: option.index, off})
		if (off) continue
		element.addEventListener('mousemove', () => { if (menu && menu.at !== option.index) mark(option.index) })
		element.addEventListener('mouseup', () => choose(option.index))
	}
	root.append(style, list)
	;(select.closest('dialog') ?? document.body).append(host)
	list.showPopover()
	const box = select.getBoundingClientRect(), below = innerHeight - box.bottom - 8, above = box.top - 8
	const down = below >= Math.min(list.offsetHeight, 200) || below >= above
	list.style.minWidth = box.width + 'px'
	list.style.maxWidth = innerWidth - 8 + 'px'
	list.style.maxHeight = Math.min(400, Math.max(60, down ? below : above)) + 'px'
	list.style.left = Math.max(4, Math.min(box.left, innerWidth - list.offsetWidth - 4)) + 'px'
	list.style.top = (down ? box.bottom + 2 : Math.max(4, box.top - 2 - list.offsetHeight)) + 'px'
	menu = {select, host, rows, at: -1}
	mark(select.selectedIndex)
}
const listOf = event => {
	const target = event.composedPath()[0], select = target instanceof Element ? target.closest('select') : null
	return select && !select.multiple && select.size <= 1 && !select.matches(':disabled') ? select : null
}
addEventListener('mousedown', event => {
	if (menu && event.composedPath().includes(menu.host)) { event.preventDefault(); return }
	const select = listOf(event), same = menu && menu.select === select
	close()
	if (!select || event.defaultPrevented || event.button !== 0) return
	event.preventDefault()
	select.focus()
	if (!same) open(select)
})
addEventListener('keydown', event => {
	if (menu) {
		const act = {ArrowDown: () => step(1), ArrowUp: () => step(-1), Enter: () => choose(menu.at), ' ': () => choose(menu.at), Escape: close, Tab: close}[event.key]
		if (!act) return
		if (event.key !== 'Tab') { event.preventDefault(); event.stopImmediatePropagation() }
		act()
		return
	}
	const select = listOf(event)
	if (select && !event.defaultPrevented && (event.key === ' ' || event.key === 'F4' || event.altKey && event.key.startsWith('Arrow'))) { event.preventDefault(); open(select) }
}, true)
addEventListener('scroll', event => { if (menu && event.target !== menu.host && !(event.composedPath().includes(menu.host))) close() }, true)
addEventListener('resize', close)
addEventListener('blur', event => { if (event.target === window) close() })
})()`
