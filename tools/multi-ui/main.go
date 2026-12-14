// multi-ui is a local web UI for multi-send. It runs the croc executable as a
// child process (send --receivers N, or --multi to receive) and shows each
// child's output in the browser. It listens on 127.0.0.1 only.
//
// From the repository root:
//
//	go run ./tools/multi-ui
//
// builds croc from this checkout into bin/multi-ui/ and opens the browser.
package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed index.html
var indexHTML []byte

type job struct {
	ID      int       `json:"id"`
	Kind    string    `json:"kind"`
	Label   string    `json:"label"`
	Code    string    `json:"code"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"-"`
	Running bool      `json:"running"`
	Exit    int       `json:"exit"`
	Status  string    `json:"status"` // last progress-ish line
	Relay   string    `json:"relay"`
	Want    int       `json:"want"` // send: --receivers
	Out     string    `json:"out"`  // recv: --out (absolute)
	Name    string    `json:"name"` // recv: --name
	Route   string    `json:"route"`
	Stopped bool      `json:"stopped"` // the user pressed Stop
	Approve bool      `json:"approve"` // send: --approve

	mu      sync.Mutex
	lines   []string
	times   []int64 // ms since Started, one per line
	partial string  // output after the last line break, e.g. croc's "(y/N)" question
	stdin   io.WriteCloser
	cancel  context.CancelFunc
}

type server struct {
	croc string
	mu   sync.Mutex
	jobs []*job
}

type startReq struct {
	Kind      string `json:"kind"` // send | recv
	Relay     string `json:"relay"`
	Pass      string `json:"pass"` // relay password, passed as CROC_PASS
	Code      string `json:"code"`
	Files     string `json:"files"` // one path per line
	Receivers int    `json:"receivers"`
	Route     string `json:"route"`
	MaxDirect *int   `json:"maxDirect,omitempty"`
	Approve   bool   `json:"approve"`
	Name      string `json:"name"`
	Out       string `json:"out"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8088", "listen address")
	crocPath := flag.String("croc", "", "path to the croc executable (default: build it from this checkout)")
	openBrowser := flag.Bool("open", true, "open the browser on start")
	flag.Parse()
	if *crocPath == "" {
		*crocPath = findCroc()
	}
	abs, err := filepath.Abs(*crocPath)
	if err == nil {
		*crocPath = abs
	}
	if _, err := os.Stat(*crocPath); err != nil {
		log.Fatalf("không tìm thấy croc: %s (cài Go rồi chạy trong thư mục repo, hoặc dùng -croc)", *crocPath)
	}
	s := &server{croc: *crocPath}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/jobs", s.list)
	mux.HandleFunc("GET /api/jobs/{id}/log", s.logs)
	mux.HandleFunc("POST /api/jobs", s.start)
	mux.HandleFunc("POST /api/jobs/{id}/stop", s.stop)
	mux.HandleFunc("POST /api/jobs/{id}/answer", s.answer)
	mux.HandleFunc("POST /api/jobs/clear", s.clear)
	mux.HandleFunc("GET /api/browse", browse)
	mux.HandleFunc("GET /api/size", folderSize)
	mux.HandleFunc("POST /api/open", openFolder)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		// Started a second time: show the one already running instead of failing.
		url := "http://" + *addr
		c := http.Client{Timeout: 2 * time.Second}
		if resp, gerr := c.Get(url + "/api/info"); gerr == nil && resp.StatusCode == http.StatusOK {
			resp.Body.Close()
			log.Printf("multi-ui đã chạy sẵn ở %s, mở lại trình duyệt", url)
			if *openBrowser {
				openURL(url)
			}
			return
		}
		log.Fatalf("không mở được %s: %v (dùng -addr 127.0.0.1:8089)", *addr, err)
	}
	url := "http://" + ln.Addr().String()
	log.Printf("multi-ui: %s  (croc: %s)", url, *crocPath)
	log.Printf("Ctrl+C để thoát (mọi phiên croc đang chạy sẽ dừng theo)")
	if *openBrowser {
		openURL(url)
	}
	// Ctrl+C stops every croc child first, so no sender keeps its room open.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		s.stopAll()
		os.Exit(0)
	}()
	log.Fatal(http.Serve(ln, mux))
}

// findCroc builds croc from the repository that contains the working folder,
// so the UI always runs the code of this checkout. Without Go or outside the
// repository it falls back to a croc executable in the folder or on PATH.
func findCroc() string {
	root := repoRoot()
	if root == "" {
		return defaultCroc()
	}
	out := filepath.Join(root, "bin", "multi-ui", "croc")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		if _, serr := os.Stat(out); serr == nil {
			log.Printf("không có lệnh go, dùng croc đã build trước: %s", out)
			return out
		}
		log.Printf("không có lệnh go, dùng croc có sẵn")
		return defaultCroc()
	}
	log.Printf("đang build croc từ %s ...", root)
	cmd := exec.Command(goBin, "build", "-o", out, ".")
	cmd.Dir = root
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("build croc thất bại: %v", err)
	}
	return out
}

// repoRoot walks up from the working folder to the croc module's go.mod.
func repoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.Contains(string(b), "module github.com/schollz/croc/") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// openURL opens the default browser; failures only matter to the log.
func openURL(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("hãy mở %s trong trình duyệt", url)
	}
}

func defaultCroc() string {
	name := "croc"
	if filepath.Separator == '\\' {
		name = "croc.exe"
	}
	if _, err := os.Stat(name); err == nil {
		return name
	}
	if p, err := exec.LookPath("croc"); err == nil {
		return p
	}
	return name
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	wd, _ := os.Getwd()
	writeJSON(w, map[string]string{"croc": s.croc, "cwd": wd, "code": newCode(), "os": runtime.GOOS})
}

func (s *server) list(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := make([]map[string]any, 0, len(s.jobs))
	for _, j := range s.jobs {
		j.mu.Lock()
		out = append(out, map[string]any{
			"id": j.ID, "kind": j.Kind, "label": j.Label, "code": j.Code,
			"running": j.Running, "exit": j.Exit, "status": j.Status,
			"elapsed": j.elapsed().Round(time.Second).String(), "lines": len(j.lines), "elapsedMs": j.elapsed().Milliseconds(),
			"relay": j.Relay, "want": j.Want, "out": j.Out, "name": j.Name, "route": j.Route, "stopped": j.Stopped,
			"approve": j.Approve, "prompt": j.prompt(),
		})
		j.mu.Unlock()
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *server) find(r *http.Request) *job {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (s *server) logs(w http.ResponseWriter, r *http.Request) {
	j := s.find(r)
	if j == nil {
		http.Error(w, "không có phiên này", http.StatusNotFound)
		return
	}
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	j.mu.Lock()
	if from < 0 || from > len(j.lines) {
		from = len(j.lines)
	}
	lines := append([]string(nil), j.lines[from:]...)
	times := append([]int64(nil), j.times[from:]...)
	next := len(j.lines)
	j.mu.Unlock()
	writeJSON(w, map[string]any{"lines": lines, "times": times, "next": next})
}

func (s *server) stop(w http.ResponseWriter, r *http.Request) {
	j := s.find(r)
	if j == nil {
		http.Error(w, "không có phiên này", http.StatusNotFound)
		return
	}
	j.mu.Lock()
	j.Stopped = j.Running
	j.mu.Unlock()
	j.cancel()
	writeJSON(w, map[string]bool{"ok": true})
}

// answer replies to croc's "(y/N)" question: let a receiver in (--approve)
// or refuse them.
func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	j := s.find(r)
	if j == nil {
		http.Error(w, "không có phiên này", http.StatusNotFound)
		return
	}
	var req struct {
		Yes bool `json:"yes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	j.mu.Lock()
	q, in := j.prompt(), j.stdin
	if q != "" {
		j.partial = ""
	}
	j.mu.Unlock()
	if q == "" {
		http.Error(w, "không còn câu hỏi nào chờ trả lời", http.StatusConflict)
		return
	}
	reply, verdict := "n\n", "từ chối"
	if req.Yes {
		reply, verdict = "y\n", "cho nhận"
	}
	// croc does not end the question's line; log it with the answer.
	j.add(q + " → " + verdict)
	if _, err := io.WriteString(in, reply); err != nil {
		http.Error(w, "croc không nhận câu trả lời: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// prompt is croc's unanswered "(y/N)" question, or "". The caller holds j.mu.
func (j *job) prompt() string {
	q := strings.TrimSpace(stripANSI(j.partial))
	if j.stdin == nil || !strings.HasSuffix(q, "(y/N)") {
		return ""
	}
	return q
}

// stopAll cancels every running child and waits briefly for them to exit.
func (s *server) stopAll() {
	s.mu.Lock()
	jobs := append([]*job(nil), s.jobs...)
	s.mu.Unlock()
	for _, j := range jobs {
		j.cancel()
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		running := false
		for _, j := range jobs {
			j.mu.Lock()
			running = running || j.Running
			j.mu.Unlock()
		}
		if !running {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// clear forgets the jobs that have finished.
func (s *server) clear(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	kept := s.jobs[:0]
	for _, j := range s.jobs {
		j.mu.Lock()
		if j.Running {
			kept = append(kept, j)
		}
		j.mu.Unlock()
	}
	s.jobs = kept
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

type entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// browse lists a folder on this machine for the file picker. With no dir it
// lists the drives (Windows) or / and the home folder.
func browse(w http.ResponseWriter, r *http.Request) {
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if dir == "" {
		var roots []entry
		if home, err := os.UserHomeDir(); err == nil {
			roots = append(roots, entry{Name: "Thư mục người dùng", Path: home, Dir: true})
		}
		if filepath.Separator == '\\' {
			for c := 'C'; c <= 'Z'; c++ {
				p := string(c) + `:\`
				if _, err := os.Stat(p); err == nil {
					roots = append(roots, entry{Name: "Ổ " + string(c) + ":", Path: p, Dir: true})
				}
			}
		} else {
			roots = append(roots, entry{Name: "/", Path: "/", Dir: true})
		}
		writeJSON(w, map[string]any{"dir": "", "parent": "", "entries": roots})
		return
	}
	dir = filepath.Clean(dir)
	items, err := os.ReadDir(dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out := make([]entry, 0, len(items))
	for _, it := range items {
		if strings.HasPrefix(it.Name(), ".") || strings.HasPrefix(it.Name(), "$") {
			continue
		}
		e := entry{Name: it.Name(), Path: filepath.Join(dir, it.Name()), Dir: it.IsDir()}
		if !e.Dir {
			if info, err := it.Info(); err == nil {
				e.Size = info.Size()
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Dir != out[b].Dir {
			return out[a].Dir
		}
		return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name)
	})
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	writeJSON(w, map[string]any{"dir": dir, "parent": parent, "entries": out})
}

// folderSize adds up the files under a folder for the file list, giving up
// after a few seconds on a huge tree (complete is then false).
func folderSize(w http.ResponseWriter, r *http.Request) {
	root := filepath.Clean(strings.TrimSpace(r.URL.Query().Get("path")))
	deadline := time.Now().Add(3 * time.Second)
	var size, files int64
	complete := true
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, as croc would fail on them anyway
		}
		if time.Now().After(deadline) {
			complete = false
			return filepath.SkipAll
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
				files++
			}
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"size": size, "files": files, "complete": complete})
}

// openFolder shows a folder (or a file's folder) in the system file manager.
func openFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		http.Error(w, "thiếu đường dẫn", http.StatusBadRequest)
		return
	}
	p := filepath.Clean(req.Path)
	info, err := os.Stat(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if info.IsDir() {
			cmd = exec.Command("explorer", p)
		} else {
			cmd = exec.Command("explorer", "/select,", p)
		}
	case "darwin":
		cmd = exec.Command("open", "-R", p)
	default:
		if !info.IsDir() {
			p = filepath.Dir(p)
		}
		cmd = exec.Command("xdg-open", p)
	}
	_ = cmd.Start()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	var req startReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if len(req.Code) < 6 {
		http.Error(w, "code phải có ít nhất 6 ký tự", http.StatusBadRequest)
		return
	}
	args := []string{"--ignore-stdin"}
	if relay := strings.TrimSpace(req.Relay); relay != "" {
		args = append(args, "--relay", relay)
	}
	var label string
	switch req.Kind {
	case "send":
		var files []string
		for _, f := range strings.Split(req.Files, "\n") {
			if f = strings.Trim(strings.TrimSpace(f), `"'`); f != "" {
				files = append(files, expandHome(f))
			}
		}
		if len(files) == 0 {
			http.Error(w, "chưa chọn file", http.StatusBadRequest)
			return
		}
		if req.Receivers < 1 {
			req.Receivers = 1
		}
		args = append(args, "send", "--receivers", strconv.Itoa(req.Receivers))
		if req.Approve {
			args = append(args, "--approve")
		}
		if req.Route != "" && req.Route != "auto" {
			args = append(args, "--route", req.Route)
		}
		if req.MaxDirect != nil {
			if *req.MaxDirect < 0 {
				http.Error(w, "số phiên croc 1-1 đồng thời phải từ 0 trở lên", http.StatusBadRequest)
				return
			}
			args = append(args, "--max-direct", strconv.Itoa(*req.MaxDirect))
		}
		args = append(args, files...)
		label = fmt.Sprintf("Gửi %d mục cho tối đa %d người", len(files), req.Receivers)
	case "recv":
		out := expandHome(strings.Trim(strings.TrimSpace(req.Out), `"'`))
		if abs, err := filepath.Abs(out); err == nil {
			out = abs
		}
		req.Out = out
		if out == "" {
			http.Error(w, "chưa chọn thư mục nhận", http.StatusBadRequest)
			return
		}
		if err := os.MkdirAll(out, 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if name := strings.TrimSpace(req.Name); name != "" {
			args = append(args, "--name", name)
			label = "Nhận: " + name
		} else {
			label = "Nhận"
		}
		args = append(args, "--out", out, "--multi")
		label += " → " + out
	default:
		http.Error(w, "kind phải là send hoặc recv", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, s.croc, args...)
	// Not a terminal, croc prints progress every 5 s; ask for it more often.
	cmd.Env = append(os.Environ(), "CROC_SECRET="+req.Code, "CROC_PROGRESS_EVERY=400ms")
	if pass := strings.TrimSpace(req.Pass); pass != "" {
		cmd.Env = append(cmd.Env, "CROC_PASS="+pass)
	}
	cmd.WaitDelay = 3 * time.Second
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	// --approve asks "(y/N)" on stdin for each receiver; the browser answers.
	var stdin io.WriteCloser
	if req.Kind == "send" && req.Approve {
		var err error
		if stdin, err = cmd.StdinPipe(); err != nil {
			cancel()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	prepareChild(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	adoptChild(cmd)

	s.mu.Lock()
	j := &job{ID: len(s.jobs) + 1, Kind: req.Kind, Label: label, Code: req.Code,
		Started: time.Now(), Running: true, cancel: cancel,
		Relay: strings.TrimSpace(req.Relay), Want: req.Receivers, Out: req.Out,
		Name: strings.TrimSpace(req.Name), Route: req.Route,
		Approve: req.Kind == "send" && req.Approve, stdin: stdin}
	s.jobs = append(s.jobs, j)
	s.mu.Unlock()
	j.add("$ croc " + strings.Join(args, " "))

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 32*1024)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				j.feed(buf[:n])
			}
			if err != nil {
				break
			}
		}
		j.mu.Lock()
		rest := j.partial
		j.partial = ""
		j.mu.Unlock()
		j.add(stripANSI(rest))
	}()
	go func() {
		err := cmd.Wait()
		pw.Close()
		<-readDone
		if stdin != nil {
			stdin.Close()
		}
		code := 0
		if err != nil {
			code = -1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
		}
		cancel()
		j.mu.Lock()
		j.Running = false
		j.Exit = code
		j.Ended = time.Now()
		j.mu.Unlock()
		j.add(fmt.Sprintf("[kết thúc, mã thoát %d]", code))
	}()
	writeJSON(w, map[string]int{"id": j.ID})
}

// elapsed is the run time so far, or the whole run once the child has ended.
// The caller holds j.mu.
func (j *job) elapsed() time.Duration {
	if !j.Ended.IsZero() {
		return j.Ended.Sub(j.Started)
	}
	return time.Since(j.Started)
}

// feed splits croc's output into lines. What follows the last line break
// stays in j.partial: croc's "(y/N)" question has no line break after it.
func (j *job) feed(b []byte) {
	j.mu.Lock()
	data := j.partial + string(b)
	var lines []string
	for {
		i := strings.IndexAny(data, "\r\n")
		if i < 0 {
			break
		}
		lines = append(lines, data[:i])
		data = data[i+1:]
	}
	if len(data) > 1<<20 { // no line break in 1 MiB: not a question, keep it as a line
		lines, data = append(lines, data), ""
	}
	j.partial = data
	j.mu.Unlock()
	for _, l := range lines {
		j.add(stripANSI(l))
	}
}

func (j *job) add(line string) {
	line = strings.TrimRight(line, " \t")
	if strings.TrimSpace(line) == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	// Progress lines come every few hundred ms: keep only the latest, with the
	// time of the first, which is when that stretch of progress began.
	now := time.Since(j.Started).Milliseconds()
	if n := len(j.lines); n > 0 && isProgress(line) && isProgress(j.lines[n-1]) {
		j.lines[n-1] = line
	} else if len(j.lines) < 50000 {
		j.lines = append(j.lines, line)
		j.times = append(j.times, now)
	}
	j.Status = line
}

// expandHome turns a leading ~ into the user's home folder, as a shell would.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// isProgress matches croc's progress lines: the sender's "[2] binh hub 64%
// 23.6 MB/s | …" and the receiver's "file: 64% (123 / 456 bytes)".
func isProgress(s string) bool {
	return strings.Contains(s, "%") && (strings.Contains(s, "|") || strings.Contains(s, "/s") || strings.HasSuffix(s, " bytes)"))
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var words = []string{"apple", "river", "cloud", "tiger", "lemon", "stone", "pixel", "ocean",
	"maple", "comet", "delta", "ember", "forest", "glider", "harbor", "island"}

func newCode() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(9000))
	parts := []string{strconv.Itoa(int(n.Int64()) + 1000)}
	for i := 0; i < 3; i++ {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(words))))
		parts = append(parts, words[k.Int64()])
	}
	return strings.Join(parts, "-")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
