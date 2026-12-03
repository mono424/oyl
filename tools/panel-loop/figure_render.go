package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Figures are rendered by TalkToBolo's own engine: TikZJax, TeX compiled to
// WebAssembly, loaded from the deployed app and run in headless Chrome. A figure
// that passes here is drawn the same way in the app's preview and PDF.

const cmPerCSSPixel = 2.54 / 96

// The largest picture this run's format has room for.
var (
	maxFigureWidthCM  = twoPageFormat.FigureWidthCM
	maxFigureHeightCM = twoPageFormat.FigureHeightCM
)

// renderedFigure is a picture as the app's engine drew it.
type renderedFigure struct {
	PNG      string
	SVG      string
	WidthCM  float64
	HeightCM float64
	TextPt   float64 // the size most of its text is set in
	// What measuring the drawing found: overlapping or clipped labels, wrong size.
	Issues []string
}

// figureRenderer draws TikZ source into dir, so tests can run without a browser.
type figureRenderer func(ctx context.Context, source, dir, name string) (*renderedFigure, error)

// renderPage mirrors texInput, workerUrl and draw in the app's src/lib/tikz.ts,
// then measures the labels in the drawn SVG.
const renderPage = `<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/tikzjax/fonts.css">
<body style="margin:0;background:#fff"><div id="out" style="display:inline-block;padding:8px"></div>
<script>
const report = (r) => fetch('/result', { method: 'POST', body: JSON.stringify(r) });
const log = [];
function texInput(source) {
  const lines = source.split('\n');
  let at = lines.findIndex((l) => /^\s*\\begin\{(tikzpicture|tikzcd)\}/.test(l));
  if (at < 0) at = lines.length;
  let preamble = lines.slice(0, at).join('\n');
  const body = lines.slice(at).join('\n');
  if (/\$|\\\(|\\\[|\\ensuremath/.test(body)) preamble = '\\usepackage{amsmath,amssymb}\n' + preamble;
  return { preamble, body };
}
// TikZJax writes letters in a private range of its fonts: readable names for the messages.
const plain = (s) => s.replace(/[\uf000-\uf0ff]/g, (c) => String.fromCharCode(c.charCodeAt(0) - 0xf000));
function measure() {
  const svg = document.querySelector('#out svg');
  const box = svg.getBoundingClientRect();
  const texts = [...svg.querySelectorAll('text')]
    .map((t) => ({ s: plain(t.textContent).trim(), r: t.getBoundingClientRect(), size: parseFloat(t.getAttribute('font-size')) }))
    .filter((t) => t.s && t.r.width > 0);
  const issues = [];
  const words = texts.filter((t) => t.s.length >= 3);
  for (let i = 0; i < words.length; i++) {
    for (let j = i + 1; j < words.length; j++) {
      const a = words[i].r, b = words[j].r;
      const w = Math.min(a.right, b.right) - Math.max(a.left, b.left);
      const h = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
      if (w > 0 && h > 0 && w * h > 0.3 * Math.min(a.width * a.height, b.width * b.height)) {
        issues.push('The labels "' + words[i].s + '" and "' + words[j].s + '" overlap.');
      }
    }
  }
  for (const t of texts) {
    if (t.r.left < box.left - 2 || t.r.right > box.right + 2 || t.r.top < box.top - 2 || t.r.bottom > box.bottom + 2) {
      issues.push('The label "' + t.s + '" runs outside the picture.');
    }
  }
  // Words only: subscripts are single letters at 5 pt, and that is fine. \\scriptsize is 7 pt.
  for (const t of words) {
    if (t.size < 6.5) issues.push('The label "' + t.s + '" is too small to read: use at least \\scriptsize.');
  }
  return { width: box.width, height: box.height, issues };
}
(async () => {
  try {
    const source = await (await fetch('/source')).text();
    const { preamble, body } = texInput(source);
    const root = location.origin + '/tikzjax';
    const code = 'const root = ' + JSON.stringify(root) + ';\n' +
      'const get = self.fetch.bind(self);\n' +
      'self.fetch = (input, init) => {\n' +
      "  const url = new URL(typeof input === 'string' ? input : input.url, root + '/');\n" +
      "  return url.href.startsWith(root + '/') && url.pathname.endsWith('.gz') ? get(url, init) : Promise.resolve(new Response(null, { status: 404 }));\n" +
      '};\n' +
      "importScripts(root + '/run-tex.js');";
    const worker = new Worker(URL.createObjectURL(new Blob([code], { type: 'text/javascript' })));
    let uid = 0;
    const calls = new Map();
    const call = (method, args) => new Promise((resolve, reject) => {
      const id = ++uid;
      calls.set(id, { resolve, reject });
      worker.postMessage({ type: 'run', uid: id, method, args });
    });
    let initialized;
    const init = new Promise((resolve) => (initialized = resolve));
    worker.onerror = () => report({ ok: false, error: 'TeX could not be loaded.', log });
    worker.onmessage = (e) => {
      const m = e.data;
      if (typeof m === 'string') { log.push(m); return; }
      if (m && m.type === 'init') { initialized(); return; }
      const c = calls.get(m && m.uid);
      if (m && m.type === 'result' && m.complete && c) { calls.delete(m.uid); c.resolve(m.payload); }
      else if (m && m.type === 'error' && c) { calls.delete(m.uid); c.reject(new Error((m.error && m.error.message) || 'TeX stopped.')); }
      else if (m && m.type === 'uncaughtError') { report({ ok: false, error: (m.error && m.error.message) || 'TeX stopped.', log }); }
    };
    await init;
    await call('load', [root]);
    const html = await call('texify', [body, { showConsole: 'true', addToPreamble: preamble }]);
    if (!/<svg[\s>]/.test(html)) throw new Error('TeX drew nothing.');
    document.getElementById('out').innerHTML = html;
    await document.fonts.ready;
    await report({ ok: true, svg: html, ...measure() });
  } catch (e) {
    await report({ ok: false, error: e.message, log });
  }
})();
</script>`

const shotPage = `<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/tikzjax/fonts.css">
<body style="margin:0;background:#fff"><div style="display:inline-block;padding:8px">%s</div>`

type renderReport struct {
	OK     bool     `json:"ok"`
	Error  string   `json:"error"`
	Log    []string `json:"log"`
	SVG    string   `json:"svg"`
	Width  float64  `json:"width"`
	Height float64  `json:"height"`
	Issues []string `json:"issues"`
}

// renderTikz draws source with the deployed app's TikZJax and writes name.png
// and name.svg into dir.
func (r *Run) renderTikz(ctx context.Context, source, dir, name string) (*renderedFigure, error) {
	chrome := findChrome()
	if chrome == "" {
		return nil, fmt.Errorf("no Chrome or Chromium found to render the figure; set CHROME to its path")
	}
	app, err := url.Parse(r.cfg.boloURL)
	if err != nil {
		return nil, err
	}
	target := &url.URL{Scheme: app.Scheme, Host: app.Host}

	proxy := httputil.NewSingleHostReverseProxy(target)
	direct := proxy.Director
	proxy.Director = func(req *http.Request) {
		direct(req)
		req.Host = target.Host
	}

	var shot string
	reports := make(chan renderReport, 1)
	mux := http.NewServeMux()
	mux.Handle("/tikzjax/", proxy)
	mux.HandleFunc("/source", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, source) })
	mux.HandleFunc("/shot", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, shotPage, shot)
	})
	mux.HandleFunc("/result", func(_ http.ResponseWriter, req *http.Request) {
		var rep renderReport
		if err := json.NewDecoder(req.Body).Decode(&rep); err != nil {
			rep = renderReport{Error: "unreadable render report: " + err.Error()}
		}
		select {
		case reports <- rep:
		default:
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, renderPage)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &http.Server{Handler: mux}
	go server.Serve(listener)
	defer server.Close()
	base := "http://" + listener.Addr().String()

	profile, err := os.MkdirTemp("", "proposal-chrome-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(profile)
	flags := []string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--hide-scrollbars", "--user-data-dir=" + profile}

	// The first Chrome draws and reports; it would stay open, so it is stopped here.
	drawCtx, stopDraw := context.WithTimeout(ctx, 2*time.Minute)
	defer stopDraw()
	draw := exec.CommandContext(drawCtx, chrome, append(flags, base+"/")...)
	if err := draw.Start(); err != nil {
		return nil, fmt.Errorf("starting Chrome: %w", err)
	}
	var rep renderReport
	select {
	case rep = <-reports:
	case <-drawCtx.Done():
		rep = renderReport{Error: "the app's TeX engine took too long"}
	}
	stopDraw()
	_ = draw.Wait()
	if !rep.OK {
		return nil, fmt.Errorf("the app's TeX engine could not draw it: %s", engineError(rep))
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	shot = rep.SVG
	pngPath, err := filepath.Abs(filepath.Join(dir, name+".png"))
	if err != nil {
		return nil, err
	}
	width, height := int(math.Ceil(rep.Width))+16, int(math.Ceil(rep.Height))+16
	shotCtx, stopShot := context.WithTimeout(ctx, time.Minute)
	defer stopShot()
	capture := exec.CommandContext(shotCtx, chrome, append(flags,
		"--force-device-scale-factor=2", "--virtual-time-budget=15000",
		fmt.Sprintf("--window-size=%d,%d", width, height), "--screenshot="+pngPath, base+"/shot")...)
	if out, err := capture.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("taking the screenshot: %w: %s", err, tail(string(out), 200))
	}
	if info, err := os.Stat(pngPath); err != nil || info.Size() < 500 {
		return nil, fmt.Errorf("the screenshot is missing or empty")
	}
	_ = os.WriteFile(filepath.Join(dir, name+".svg"), []byte(rep.SVG), 0o644)

	fig := &renderedFigure{PNG: pngPath, SVG: rep.SVG, WidthCM: rep.Width * cmPerCSSPixel, HeightCM: rep.Height * cmPerCSSPixel, TextPt: commonFontSize(rep.SVG), Issues: rep.Issues}
	if fig.WidthCM > maxFigureWidthCM {
		fig.Issues = append(fig.Issues, fmt.Sprintf("The picture is %.1f cm wide; the limit is %.1f cm.", fig.WidthCM, maxFigureWidthCM))
	}
	if fig.HeightCM > maxFigureHeightCM {
		fig.Issues = append(fig.Issues, fmt.Sprintf("The picture is %.1f cm tall; the limit is %.1f cm, or the text outgrows its pages.", fig.HeightCM, maxFigureHeightCM))
	}
	return fig, nil
}

// engineError picks TeX's own message about what went wrong out of its log.
func engineError(rep renderReport) string {
	for i, line := range rep.Log {
		if strings.HasPrefix(line, "!") {
			msg := strings.TrimSpace(strings.TrimPrefix(line, "!"))
			for _, next := range rep.Log[i+1:] {
				if strings.HasPrefix(next, "l.") {
					return msg + " At: " + strings.TrimSpace(next)
				}
			}
			return msg
		}
	}
	if rep.Error != "" {
		return rep.Error
	}
	return "TeX stopped"
}

func findChrome() string {
	if c := os.Getenv("CHROME"); c != "" {
		return c
	}
	for _, c := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	for _, c := range []string{"google-chrome", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

var svgFontSizeRe = regexp.MustCompile(`font-size="([\d.]+)"`)

// commonFontSize reads the size most of a drawing's text is set in. Its SVG units are points.
func commonFontSize(svg string) float64 {
	counts := map[string]int{}
	best := ""
	for _, m := range svgFontSizeRe.FindAllStringSubmatch(svg, -1) {
		counts[m[1]]++
		if counts[m[1]] > counts[best] {
			best = m[1]
		}
	}
	size := 0.0
	fmt.Sscan(best, &size)
	return size
}

// retryRender tries again when the connection to the app failed, which says nothing
// about the picture and should not cost the drawer an attempt.
func retryRender(render figureRenderer) figureRenderer {
	return func(ctx context.Context, source, dir, name string) (*renderedFigure, error) {
		var fig *renderedFigure
		var err error
		for try := 1; try <= 3; try++ {
			fig, err = render(ctx, source, dir, name)
			if err == nil || ctx.Err() != nil || !engineUnreachable(err) {
				break
			}
		}
		return fig, err
	}
}

func engineUnreachable(err error) bool {
	for _, sign := range []string{"network error", "could not be loaded", "took too long"} {
		if strings.Contains(err.Error(), sign) {
			return true
		}
	}
	return false
}
