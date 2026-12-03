package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The final result of a run is a LaTeX document in the student's TalkToBolo app.
// Go talks to TalkToBolo's MCP server itself with a personal API key: no model
// handles the text, and the same document is updated on every publish.

const defaultBoloURL = "https://talktobolo.stg.spky.cloud/mcp"

// boloDoc is what a run remembers about its document (bolo.json).
type boloDoc struct {
	ID    string `json:"document_id"`
	URL   string `json:"url"`
	Title string `json:"title"`
	// What this tool last wrote, to notice edits made in the app since.
	ContentSHA256 string `json:"content_sha256"`
}

// boloStored is a document as get_document returns it.
type boloStored struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Format    string `json:"format"`
	CiteStyle string `json:"cite_style"`
	Content   string `json:"content"`
	Papers    []struct {
		ID      string `json:"id"`
		CiteKey string `json:"cite_key"`
		Authors string `json:"authors"`
		Title   string `json:"title"`
		Year    string `json:"year"`
		Venue   string `json:"venue"`
		URL     string `json:"url"`
	} `json:"papers"`
}

// publish writes the draft to TalkToBolo and returns the document's URL. A draft
// that would render wrongly is refused.
func (r *Run) publish(ctx context.Context, d *Draft) (string, error) {
	if d.Format == formatCS264 {
		if !r.cfg.boloCourseSet {
			return "", errors.New("a CS 264 outline goes to TalkToBolo only with an explicit -bolo-course: the default course is the BioE one")
		}
		published := *d
		published.Papers = bibPapers(d.Bib)
		d = &published
	}
	if issues := r.draftIssues(d); len(issues) > 0 {
		return "", fmt.Errorf("the LaTeX is not ready to publish:\n- %s", strings.Join(issues, "\n- "))
	}
	if err := d.save(r.out); err != nil {
		return "", err
	}
	if r.cfg.dryRun {
		r.logf("dry run: wrote %s, skipped TalkToBolo", filepath.Join(r.out, "proposal.tex"))
		return filepath.Join(r.out, "proposal.tex"), nil
	}
	key, err := boloKey(r.cfg)
	if err != nil {
		return "", err
	}
	client := &boloClient{url: r.cfg.boloURL, key: key, http: &http.Client{Timeout: 90 * time.Second}}
	if err := client.connect(ctx); err != nil {
		return "", err
	}
	doc, err := r.uploadDraft(ctx, client, d)
	if err != nil {
		return "", err
	}
	r.logf("published: %s", doc.URL)
	if f, err := os.OpenFile(filepath.Join(r.out, "summary.md"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "\nTalkToBolo document: %s\n", doc.URL)
		f.Close()
	}
	return doc.URL, nil
}

// uploadDraft creates the run's document, or updates the one it made before,
// and then checks what the server stored against the local source.
func (r *Run) uploadDraft(ctx context.Context, c *boloClient, d *Draft) (*boloDoc, error) {
	statePath := filepath.Join(r.out, "bolo.json")
	tex := d.source()
	title := d.Title + r.cfg.titleSuffix

	var doc *boloDoc
	if b, err := os.ReadFile(statePath); err == nil {
		doc = &boloDoc{}
		if err := json.Unmarshal(b, doc); err != nil || doc.ID == "" {
			doc = nil
		}
	}

	if doc == nil {
		r.logf("creating the TalkToBolo document")
		var made boloStored
		if err := c.toolJSON(ctx, "create_document", map[string]any{
			"course_id": r.cfg.boloCourse, "format": "tex", "title": title, "content": tex,
		}, &made); err != nil {
			return nil, err
		}
		if made.ID == "" {
			return nil, errors.New("create_document returned no document id")
		}
		doc = &boloDoc{ID: made.ID, URL: made.URL, Title: title, ContentSHA256: sha256Hex(tex)}
		saveBoloState(statePath, doc)
	} else {
		r.logf("updating the TalkToBolo document %s", doc.ID)
		var current boloStored
		if err := c.toolJSON(ctx, "get_document", map[string]any{"document_id": doc.ID}, &current); err != nil {
			return nil, err
		}
		// Replacing the text would silently drop what the student wrote in the app.
		if normalizeTeX(current.Content) != normalizeTeX(tex) && sha256Hex(current.Content) != doc.ContentSHA256 && !r.cfg.boloOverwrite {
			return nil, fmt.Errorf("the document was edited in the app since the last publish; rerun with -bolo-overwrite to replace it: %s", doc.URL)
		}
		if _, err := c.tool(ctx, "write_document", map[string]any{"document_id": doc.ID, "mode": "replace", "content": tex}); err != nil {
			return nil, err
		}
	}

	var stored boloStored
	if err := c.toolJSON(ctx, "get_document", map[string]any{"document_id": doc.ID}, &stored); err != nil {
		return nil, err
	}
	if err := r.syncPapers(ctx, c, doc.ID, d.Papers, &stored); err != nil {
		return nil, err
	}
	if _, err := c.tool(ctx, "update_document", map[string]any{"document_id": doc.ID, "title": title, "cite_style": "numeric"}); err != nil {
		return nil, err
	}

	if err := c.toolJSON(ctx, "get_document", map[string]any{"document_id": doc.ID}, &stored); err != nil {
		return nil, err
	}
	if err := stored.verify(tex, d); err != nil {
		return nil, fmt.Errorf("%s: %w", doc.URL, err)
	}
	doc.URL, doc.Title, doc.ContentSHA256 = stored.URL, title, sha256Hex(stored.Content)
	saveBoloState(statePath, doc)
	return doc, nil
}

// syncPapers adds missing papers and brings changed ones up to date.
func (r *Run) syncPapers(ctx context.Context, c *boloClient, id string, papers []Paper, stored *boloStored) error {
	for _, p := range papers {
		details := map[string]any{"title": p.Title, "authors": p.Authors, "year": p.Year, "venue": p.Venue, "url": p.URL}
		var existing *struct {
			ID      string `json:"id"`
			CiteKey string `json:"cite_key"`
			Authors string `json:"authors"`
			Title   string `json:"title"`
			Year    string `json:"year"`
			Venue   string `json:"venue"`
			URL     string `json:"url"`
		}
		for i := range stored.Papers {
			if stored.Papers[i].CiteKey == p.CiteKey {
				existing = &stored.Papers[i]
			}
		}
		switch {
		case existing == nil:
			details["document_id"], details["cite_key"] = id, p.CiteKey
			if _, err := c.tool(ctx, "add_paper", details); err != nil {
				return err
			}
		case existing.Title != p.Title || existing.Authors != p.Authors || existing.Year != p.Year || existing.Venue != p.Venue || existing.URL != p.URL:
			details["paper_id"] = existing.ID
			if _, err := c.tool(ctx, "update_paper", details); err != nil {
				return err
			}
		}
	}
	return nil
}

// verify compares the server's copy with the local source.
func (s *boloStored) verify(tex string, d *Draft) error {
	if s.Format != "tex" {
		return fmt.Errorf("stored format is %q, not tex", s.Format)
	}
	want, got := normalizeTeX(tex), normalizeTeX(s.Content)
	if want != got {
		i := 0
		for i < len(want) && i < len(got) && want[i] == got[i] {
			i++
		}
		return fmt.Errorf("stored text differs from proposal.tex at byte %d", i)
	}
	have := map[string]bool{}
	for _, p := range s.Papers {
		have[p.CiteKey] = true
	}
	for _, p := range d.Papers {
		if !have[p.CiteKey] {
			return fmt.Errorf("paper %s is missing from the document", p.CiteKey)
		}
	}
	if s.CiteStyle != "numeric" {
		return fmt.Errorf("citation style is %q, not numeric", s.CiteStyle)
	}
	return nil
}

func normalizeTeX(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func saveBoloState(path string, doc *boloDoc) {
	if b, err := json.MarshalIndent(doc, "", "  "); err == nil {
		_ = os.WriteFile(path, b, 0o644)
	}
}

// boloKey finds the personal API key: the environment first, then a private file.
func boloKey(cfg config) (string, error) {
	if k := strings.TrimSpace(os.Getenv("TALKTOBOLO_API_KEY")); k != "" {
		return k, nil
	}
	b, err := os.ReadFile(cfg.boloKeyFile)
	if err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b)), nil
	}
	return "", fmt.Errorf("no TalkToBolo API key: create one in the app under Settings, API keys, then set TALKTOBOLO_API_KEY or save it in %s", cfg.boloKeyFile)
}

func defaultBoloKeyFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "talktobolo.key"
	}
	return filepath.Join(home, ".config", "proposal-loop", "talktobolo.key")
}

// boloClient is a small MCP client over Streamable HTTP.
type boloClient struct {
	url, key string
	session  string
	nextID   int
	http     *http.Client
}

type rpcReply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *boloClient) connect(ctx context.Context) error {
	_, err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "proposal-loop", "version": "1"},
	})
	if err != nil {
		return fmt.Errorf("connecting to TalkToBolo: %w", err)
	}
	// A notification has no reply worth reading.
	_, _ = c.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return nil
}

// tool calls an MCP tool and returns its text. Anything but creating a document
// is safe to send again after a network failure.
func (c *boloClient) tool(ctx context.Context, name string, args map[string]any) (string, error) {
	attempts := 3
	if name == "create_document" {
		attempts = 1
	}
	var last error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-time.After(time.Duration(i*3) * time.Second):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		raw, err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
		if err != nil {
			last = err
			continue
		}
		var result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return "", fmt.Errorf("%s: unreadable result: %w", name, err)
		}
		var b strings.Builder
		for _, p := range result.Content {
			b.WriteString(p.Text)
		}
		if result.IsError {
			return "", fmt.Errorf("%s: %s", name, b.String())
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("%s: %w", name, last)
}

func (c *boloClient) toolJSON(ctx context.Context, name string, args map[string]any, v any) error {
	text, err := c.tool(ctx, name, args)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(text), v); err != nil {
		return fmt.Errorf("%s: unreadable reply: %w", name, err)
	}
	return nil
}

func (c *boloClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID
	body, err := c.post(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	reply, err := readReply(body, id)
	if err != nil {
		return nil, err
	}
	if reply.Error != nil {
		return nil, fmt.Errorf("%s (code %d)", reply.Error.Message, reply.Error.Code)
	}
	return reply.Result, nil
}

func (c *boloClient) post(ctx context.Context, message any) ([]byte, error) {
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if s := res.Header.Get("Mcp-Session-Id"); s != "" {
		c.session = s
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, errors.New("TalkToBolo rejected the API key: it is unknown or revoked")
	case res.StatusCode >= 300:
		return nil, fmt.Errorf("TalkToBolo answered HTTP %d: %s", res.StatusCode, tail(string(body), 300))
	}
	return body, nil
}

// readReply finds the reply to a request in a JSON body or a server-sent event stream.
func readReply(body []byte, id int) (*rpcReply, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var reply rpcReply
		if err := json.Unmarshal(trimmed, &reply); err != nil {
			return nil, fmt.Errorf("unreadable reply: %w", err)
		}
		return &reply, nil
	}
	want := fmt.Sprint(id)
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var reply rpcReply
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &reply) == nil && string(reply.ID) == want {
			return &reply, nil
		}
	}
	return nil, fmt.Errorf("no reply in the response: %s", tail(string(body), 200))
}
