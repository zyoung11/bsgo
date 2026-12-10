//go:build windows

package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
)

const logCaptureBytes = 256 * 1024

// LogCapture is a bounded buffer that drops its oldest bytes when full, so a long run cannot
// grow the tray process.
type LogCapture struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

var serverLog = &LogCapture{cap: logCaptureBytes}

func (l *LogCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) > l.cap {
		l.buf = l.buf[len(l.buf)-l.cap:]
	}
	return len(p), nil
}

func (l *LogCapture) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}

func (l *LogCapture) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = l.buf[:0]
}

// priorityWriter writes to primary and falls back to secondary on error. io.MultiWriter would
// drop the bytes instead, and under the windowsgui subsystem os.Stdout is a null handle.
type priorityWriter struct {
	primary, secondary io.Writer
}

func (w *priorityWriter) Write(p []byte) (int, error) {
	n, err := w.primary.Write(p)
	if err == nil {
		return n, nil
	}
	return w.secondary.Write(p)
}

var logViewerURL string

const logViewerHTML = `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<title>bsgo log</title>
<style>
  html, body { margin: 0; padding: 0; }
  body { background: #1e1e1e; color: #dddddd; font-family: Consolas, "Courier New", monospace; font-size: 13px; padding: 8px 12px; box-sizing: border-box; }
  pre#log { white-space: pre-wrap; word-break: break-all; margin: 0; }
  #status { position: fixed; top: 6px; right: 12px; opacity: 0.55; font-size: 11px; user-select: none; }
</style>
</head>
<body>
<pre id="log"></pre>
<div id="status">connecting…</div>
<script>
const logEl = document.getElementById('log');
const statusEl = document.getElementById('status');
let busy = false;
async function poll() {
  if (busy) { setTimeout(poll, 2000); return; }
  busy = true;
  try {
    const r = await fetch('/log?t=' + Date.now(), { cache: 'no-store' });
    const t = await r.text();
    logEl.textContent = t;
    statusEl.textContent = 'live · ' + new Date().toLocaleTimeString();
  } catch (e) {
    statusEl.textContent = 'disconnected';
  } finally {
    busy = false;
    setTimeout(poll, 2000);
  }
}
poll();
</script>
</body>
</html>`

// initLogViewer binds the log viewer to a port the operating system picks free, and serves it in
// the background. It returns that port, so the tray opens the page without a configured one and a
// taken port cannot stop the program.
func initLogViewer() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen: %w", err)
	}

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		listener.Close()
		return 0, fmt.Errorf("listen: no TCP address")
	}

	http.HandleFunc("/", logViewerHandler)
	go func() {
		if err := http.Serve(listener, nil); err != nil {
			log.Printf("[-] log viewer stopped: %v", err)
		}
	}()
	return addr.Port, nil
}

func logViewerHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	switch r.URL.Path {
	case "/log":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, serverLog.String())
	case "/log/view":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, logViewerHTML)
	default:
		http.NotFound(w, r)
	}
}
