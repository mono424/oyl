package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBolo is a small in-memory TalkToBolo MCP server.
type fakeBolo struct {
	t      *testing.T
	sse    bool
	loses  bool // write_document answers "saved" and keeps nothing, as the old bug did
	calls  []string
	doc    *boloStored
	nextID int
}

func (f *fakeBolo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer sc_test" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     *int   `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		f.t.Fatal(err)
	}
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any = map[string]any{"protocolVersion": "2025-06-18"}
	if req.Method == "tools/call" {
		f.calls = append(f.calls, req.Params.Name)
		text, isErr := f.call(req.Params.Name, req.Params.Arguments)
		result = map[string]any{"isError": isErr, "content": []map[string]string{{"type": "text", "text": text}}}
	}
	reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
	if f.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(reply)
}

func (f *fakeBolo) call(name string, a map[string]any) (string, bool) {
	str := func(k string) string { s, _ := a[k].(string); return s }
	switch name {
	case "create_document":
		f.doc = &boloStored{ID: "document:d1", URL: "https://app/doc", Title: str("title"), Format: str("format"), Content: str("content"), CiteStyle: "author-year"}
	case "write_document":
		if !f.loses {
			f.doc.Content = str("content")
		}
		return `{"status":"saved"}`, false
	case "add_paper":
		f.nextID++
		p := struct {
			ID      string `json:"id"`
			CiteKey string `json:"cite_key"`
			Authors string `json:"authors"`
			Title   string `json:"title"`
			Year    string `json:"year"`
			Venue   string `json:"venue"`
			URL     string `json:"url"`
		}{ID: fmt.Sprintf("paper:p%d", f.nextID), CiteKey: str("cite_key"), Authors: str("authors"), Title: str("title"), Year: str("year"), Venue: str("venue"), URL: str("url")}
		f.doc.Papers = append(f.doc.Papers, p)
		return `{"created":true}`, false
	case "update_paper":
		for i := range f.doc.Papers {
			if f.doc.Papers[i].ID == str("paper_id") {
				f.doc.Papers[i].Title = str("title")
			}
		}
		return `{}`, false
	case "update_document":
		f.doc.Title, f.doc.CiteStyle = str("title"), str("cite_style")
		return `{}`, false
	case "get_document":
	default:
		return "unknown tool " + name, true
	}
	b, _ := json.Marshal(f.doc)
	return string(b), false
}

func testRun(t *testing.T, f *fakeBolo) (*Run, *boloClient) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	r := &Run{cfg: config{boloCourse: "course:c1", timeout: time.Minute}, out: t.TempDir()}
	c := &boloClient{url: srv.URL, key: "sc_test", http: srv.Client()}
	if err := c.connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r, c
}

func TestPublishCreatesThenUpdatesTheSameDocument(t *testing.T) {
	for _, sse := range []bool{false, true} {
		f := &fakeBolo{t: t, sse: sse}
		r, c := testRun(t, f)
		ctx := context.Background()

		d := goodDraft()
		doc, err := r.uploadDraft(ctx, c, d)
		if err != nil {
			t.Fatal(err)
		}
		if doc.ID != "document:d1" || f.doc.Content != d.source() || f.doc.CiteStyle != "numeric" || len(f.doc.Papers) != 1 {
			t.Fatalf("after create: %+v", f.doc)
		}

		d.Body += "\n\nMore text."
		d.Papers[0].Title = "A corrected title"
		f.calls = nil
		doc2, err := r.uploadDraft(ctx, c, d)
		if err != nil {
			t.Fatal(err)
		}
		if doc2.ID != doc.ID || f.doc.Content != d.source() || f.doc.Papers[0].Title != "A corrected title" || len(f.doc.Papers) != 1 {
			t.Fatalf("after update: %+v", f.doc)
		}
		joined := strings.Join(f.calls, ",")
		if strings.Contains(joined, "create_document") || !strings.Contains(joined, "write_document") || !strings.Contains(joined, "update_paper") {
			t.Errorf("update calls: %s", joined)
		}
	}
}

func TestPublishNoticesTextThatWasNotStored(t *testing.T) {
	f := &fakeBolo{t: t}
	r, c := testRun(t, f)
	ctx := context.Background()
	d := goodDraft()
	if _, err := r.uploadDraft(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	f.loses = true
	d.Body += "\n\nMore text."
	_, err := r.uploadDraft(ctx, c, d)
	if err == nil || !strings.Contains(err.Error(), "differs from proposal.tex") {
		t.Fatalf("err = %v", err)
	}
}

func TestPublishKeepsEditsMadeInTheAppUnlessToldOtherwise(t *testing.T) {
	f := &fakeBolo{t: t}
	r, c := testRun(t, f)
	ctx := context.Background()
	d := goodDraft()
	if _, err := r.uploadDraft(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	f.doc.Content += "\nA sentence the student added."
	edited := f.doc.Content
	d.Body += "\n\nMore text."

	_, err := r.uploadDraft(ctx, c, d)
	if err == nil || !strings.Contains(err.Error(), "edited in the app") {
		t.Fatalf("err = %v", err)
	}
	if f.doc.Content != edited {
		t.Error("the student's text was overwritten")
	}

	r.cfg.boloOverwrite = true
	if _, err := r.uploadDraft(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	if f.doc.Content != d.source() {
		t.Error("overwrite did not replace the text")
	}
}

func TestToolErrorsAndBadKeysAreReported(t *testing.T) {
	f := &fakeBolo{t: t}
	r, c := testRun(t, f)
	if _, err := c.tool(context.Background(), "no_such_tool", nil); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("err = %v", err)
	}
	_ = r

	srv := httptest.NewServer(f)
	defer srv.Close()
	bad := &boloClient{url: srv.URL, key: "sc_wrong", http: srv.Client()}
	if err := bad.connect(context.Background()); err == nil || !strings.Contains(err.Error(), "rejected the API key") {
		t.Errorf("err = %v", err)
	}
}

func TestBoloKeyComesFromTheEnvironmentOrAPrivateFile(t *testing.T) {
	t.Setenv("TALKTOBOLO_API_KEY", "")
	file := filepath.Join(t.TempDir(), "key")
	if _, err := boloKey(config{boloKeyFile: file}); err == nil || !strings.Contains(err.Error(), "Settings") {
		t.Errorf("err = %v", err)
	}
	if err := os.WriteFile(file, []byte("sc_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k, _ := boloKey(config{boloKeyFile: file}); k != "sc_file" {
		t.Errorf("key = %q", k)
	}
	t.Setenv("TALKTOBOLO_API_KEY", "sc_env")
	if k, _ := boloKey(config{boloKeyFile: file}); k != "sc_env" {
		t.Errorf("key = %q", k)
	}
}
