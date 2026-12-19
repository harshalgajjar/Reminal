// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reminal/internal/client"
)

// headAsk answers every verb with what answers holds for it (a JSON
// result), as the extension would.
func headAsk(answers map[string]string) browserAsk {
	return func(verb string, _ map[string]any) (client.BrowserResp, error) {
		r, ok := answers[verb]
		if !ok {
			r = `"Done."`
		}
		return client.BrowserResp{OK: true, Result: json.RawMessage(r)}, nil
	}
}

// firstText: a result's first text block.
func firstText(t *testing.T, blocks []any) string {
	t.Helper()
	for _, b := range blocks {
		if m, ok := b.(map[string]any); ok && m["type"] == "text" {
			s, _ := m["text"].(string)
			return s
		}
	}
	t.Fatalf("no text block in %v", blocks)
	return ""
}

// Every browser tool's result starts with a line naming the tool and what
// it was asked (its key argument), so two answers to different calls never
// read the same (a local model shown them as user turns took a run of the
// same "Waited 2 s." for the person repeating themselves). A page's words
// still come marked as information, on the line after.
func TestEveryBrowserResultSaysWhatItAnswers(t *testing.T) {
	dir := t.TempDir()
	upload := filepath.Join(dir, "invoice.txt")
	if err := os.WriteFile(upload, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pageText := `"Sign in (https://claude.ai/login?next=%2Fchat&token=abc#top)\n\nWelcome back"`
	cases := []struct {
		tool   string
		args   string
		answer string
		head   string
	}{
		{"browser_tabs_context", `{}`, `"[{\"id\":5}]"`, "browser_tabs_context:"},
		{"browser_tabs_create", `{"url":"https://example.com/a"}`, `"Opened tab 7."`, "browser_tabs_create url=https://example.com/a:"},
		{"browser_navigate", `{"url":"https://u:pw@example.com/b?code=secret#x","tabId":5}`, `"Went to it."`, "browser_navigate url=https://example.com/b tabId=5:"},
		{"browser_screenshot", `{"fullPage":true}`, `{"image":"AAA","mimeType":"image/png","note":"800x2400 full page"}`, "browser_screenshot fullPage=true:"},
		{"browser_read_page", `{"filter":"interactive"}`, `"Orders (http://127.0.0.1:8088/orders.html)\nbutton \"Load\" [ref_3]"`, "browser_read_page page=http://127.0.0.1:8088/orders.html filter=interactive:"},
		{"browser_get_page_text", `{}`, pageText, "browser_get_page_text page=https://claude.ai/login:"},
		{"browser_click", `{"ref":"ref_12"}`, `"Clicked button \"Continue\" at 10, 20."`, "browser_click ref=ref_12:"},
		{"browser_click", `{"x":100,"y":200.5}`, `"Clicked the page at 100, 200."`, "browser_click x=100 y=200.5:"},
		{"browser_type", `{"text":"hello there","ref":"ref_4"}`, `"Typed 11 characters into textbox \"Name\"."`, "browser_type ref=ref_4:"},
		{"browser_key", `{"key":"Enter"}`, `"Pressed Enter."`, "browser_key key=Enter:"},
		{"browser_scroll", `{"direction":"up","amount":5}`, `"Scrolled up."`, "browser_scroll direction=up amount=5:"},
		{"browser_tabs_close", `{"tabId":9}`, `"Closed tab 9."`, "browser_tabs_close tabId=9:"},
		{"browser_tabs_select", `{"tabId":9}`, `"Selected tab 9."`, "browser_tabs_select tabId=9:"},
		{"browser_hover", `{"ref":"ref_2"}`, `"Moved the mouse over link \"Menu\" at 1, 2."`, "browser_hover ref=ref_2:"},
		{"browser_drag", `{"startRef":"ref_1","endRef":"ref_2"}`, `"Dragged a to b (3, 4)."`, "browser_drag startRef=ref_1 endRef=ref_2:"},
		{"browser_select_option", `{"ref":"ref_6","values":["Large","Red"]}`, `"Chose Large, Red."`, "browser_select_option ref=ref_6 values=Large,Red:"},
		{"browser_fill_form", `{"fields":[{"ref":"ref_1","value":"Grace"},{"ref":"ref_2","value":true}]}`, `"ref_1 typed\nref_2 checked"`, "browser_fill_form fields=ref_1,ref_2:"},
		{"browser_wait_for", `{"time":2}`, `"Waited 2 s."`, "browser_wait_for time=2:"},
		{"browser_wait_for", `{"text":"Sign in"}`, `"\"Sign in\" is on the page (after 1.2 s)."`, `browser_wait_for text="Sign in":`},
		{"browser_wait_for", `{"textGone":"Loading"}`, `"\"Loading\" is gone (after 0.3 s)."`, "browser_wait_for textGone=Loading:"},
		{"browser_find", `{"query":"button order"}`, `"Shop (http://x/)\nbutton \"Order\" [ref_9]"`, `browser_find query="button order":`},
		{"browser_resize", `{"width":375,"height":812}`, `"The page is laid out at 375x812."`, "browser_resize width=375 height=812:"},
		{"browser_handle_dialog", `{"accept":false}`, `"Dismissed the confirm \"Leave?\"."`, "browser_handle_dialog accept=false:"},
		{"browser_console_messages", `{"level":"error"}`, `"[error] it broke"`, "browser_console_messages level=error:"},
		{"browser_network_requests", `{"requestId":"r12"}`, `"GET http://x/\nstatus: 200"`, "browser_network_requests requestId=r12:"},
		{"browser_evaluate", `{"expression":"document.title"}`, `"Tools"`, "browser_evaluate expression=document.title:"},
		{"browser_file_upload", `{"ref":"ref_8","paths":[` + jsonString(upload) + `]}`, `"Gave 1 file to the field: invoice.txt."`, "browser_file_upload ref=ref_8 paths=invoice.txt:"},
		{"browser_downloads", `{"wait":5}`, `"report.txt: done"`, "browser_downloads wait=5:"},
		{"browser_cookies", `{"action":"delete","name":"theme"}`, `"Deleted 1 cookie."`, "browser_cookies action=delete name=theme:"},
		{"browser_storage", `{"kind":"session","action":"get","key":"plan"}`, `"plan\nf"`, "browser_storage kind=session action=get key=plan:"},
		{"browser_emulate", `{"colorScheme":"dark"}`, `"This tab now has a dark colour scheme."`, "browser_emulate colorScheme=dark:"},
		{"browser_batch", `{"actions":[{"tool":"fill_form","args":{"fields":[{"ref":"ref_1","value":"x"}]}},{"tool":"browser_click","args":{"ref":"ref_2"}},{"tool":"wait_for","args":{"time":1}}]}`,
			`{"parts":[{"text":"1. fill_form: ok"},{"text":"2. click: Clicked."},{"text":"3. wait_for: Waited 1 s."}]}`, "browser_batch actions=fill_form,click,wait_for:"},
		{"browser_pdf_save", `{"path":` + jsonString(filepath.Join(dir, "page.pdf")) + `}`, `{"pdf":"JVBERg=="}`, "browser_pdf_save path=" + filepath.Join(dir, "page.pdf") + ":"},
	}
	covered := map[string]bool{}
	for _, c := range cases {
		covered[c.tool] = true
		var args map[string]any
		if err := json.Unmarshal([]byte(c.args), &args); err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		blocks, err := mcpBrowserVia(c.tool, args, headAsk(map[string]string{strings.TrimPrefix(c.tool, "browser_"): c.answer}))
		if err != nil {
			t.Errorf("%s %s: %v", c.tool, c.args, err)
			continue
		}
		text := firstText(t, blocks)
		lines := strings.SplitN(text, "\n", 3)
		if lines[0] != c.head {
			t.Errorf("%s %s: the first line is %q, want %q", c.tool, c.args, lines[0], c.head)
		}
		if len(lines[0]) > 200 {
			t.Errorf("%s: a head of %d bytes", c.tool, len(lines[0]))
		}
		if browserPageTools[c.tool] || c.tool == "browser_batch" {
			if len(lines) < 2 || lines[1] != pageNote {
				t.Errorf("%s: the page's words are not marked on the line after the head: %q", c.tool, text)
			}
		}
		// The rest of the answer is still all there.
		var said string
		if json.Unmarshal([]byte(c.answer), &said) == nil && !strings.HasSuffix(text, said) {
			t.Errorf("%s: the answer %q is not kept whole in %q", c.tool, said, text)
		}
		if c.tool == "browser_screenshot" {
			if m, _ := blocks[0].(map[string]any); m["type"] != "image" || m["data"] != "AAA" {
				t.Errorf("the screenshot's image block changed: %v", blocks[0])
			}
		}
	}
	// Every browser tool is in the table.
	obj := func(props map[string]any, _ ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	for _, tl := range browserTools(obj, str, personBrowserWords) {
		if n, _ := tl["name"].(string); !covered[n] {
			t.Errorf("%s has no case here", n)
		}
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// A head names the field, never what was typed into it: a typed text or a
// field's value may be a password, and a cookie's or a stored value a
// sign-in.
func TestBrowserResultHeadNeverSaysWhatWasTyped(t *testing.T) {
	const secret = "hunter2-Secret"
	for _, c := range []struct{ tool, args string }{
		{"browser_type", `{"text":"` + secret + `","ref":"ref_4"}`},
		{"browser_type", `{"text":"` + secret + `"}`},
		{"browser_fill_form", `{"fields":[{"ref":"ref_1","value":"` + secret + `"}]}`},
		{"browser_cookies", `{"action":"set","name":"sid","value":"` + secret + `"}`},
		{"browser_storage", `{"action":"set","key":"tok","value":"` + secret + `"}`},
		{"browser_handle_dialog", `{"accept":true,"promptText":"` + secret + `"}`},
		{"browser_navigate", `{"url":"https://me:` + secret + `@x.com/p?t=` + secret + `#` + secret + `"}`},
		{"browser_batch", `{"actions":[{"tool":"type","args":{"text":"` + secret + `"}}]}`},
	} {
		var args map[string]any
		if err := json.Unmarshal([]byte(c.args), &args); err != nil {
			t.Fatal(err)
		}
		blocks, err := mcpBrowserVia(c.tool, args, headAsk(nil))
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		head, _, _ := strings.Cut(firstText(t, blocks), "\n")
		if !strings.HasPrefix(head, c.tool) {
			t.Errorf("%s: no head: %q", c.tool, head)
		}
		if strings.Contains(head, secret) || strings.Contains(head, "hunter2") {
			t.Errorf("%s: the head says the typed value: %q", c.tool, head)
		}
	}
}

// Two different calls never answer the same, even when the browser's own
// answers to them are the same words.
func TestDifferentBrowserCallsGiveDifferentResults(t *testing.T) {
	run := func(tool, args, answer string) string {
		var a map[string]any
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			t.Fatal(err)
		}
		blocks, err := mcpBrowserVia(tool, a, headAsk(map[string]string{strings.TrimPrefix(tool, "browser_"): answer}))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return firstText(t, blocks)
	}
	for _, p := range [][2]string{
		{run("browser_get_page_text", `{}`, `"Home (https://a.example/one)\n\nHi"`), run("browser_get_page_text", `{}`, `"Home (https://a.example/two)\n\nHi"`)},
		{run("browser_wait_for", `{"time":2}`, `"Waited 2 s."`), run("browser_wait_for", `{"time":3}`, `"Waited 3 s."`)},
		{run("browser_click", `{"ref":"ref_1"}`, `"Clicked."`), run("browser_click", `{"ref":"ref_2"}`, `"Clicked."`)},
		{run("browser_wait_for", `{"text":"Sign in"}`, `"Found (after 1.0 s)."`), run("browser_wait_for", `{"text":"Continue"}`, `"Found (after 1.0 s)."`)},
	} {
		a, _, _ := strings.Cut(p[0], "\n")
		b, _, _ := strings.Cut(p[1], "\n")
		if a == b {
			t.Errorf("two different calls start the same: %q", a)
		}
	}
	// A long argument is clipped, and said on one line.
	long := run("browser_find", `{"query":"`+strings.Repeat("word ", 60)+`\nnext"}`, `"none"`)
	head, _, _ := strings.Cut(long, "\n")
	if len(head) > 120 || !strings.HasPrefix(head, "browser_find query=") {
		t.Errorf("a long argument's head: %q", head)
	}
}
