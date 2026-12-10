// ic7610: phone / FT8 presets for the Icom IC-7610 over the LAN, with a
// control panel shown in the web browser.
//
// Copyright (C) 2026 Audric IW1GEU. License: GPL-3.0-or-later.
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed ui/index.html
var indexHTML []byte

const listenAddr = "127.0.0.1:7610"

type Config struct {
	Host           string `json:"host"`
	ControlPort    int    `json:"controlPort"`
	User           string `json:"user"`
	Password       string `json:"password"`
	CivAddress     string `json:"civAddress"`
	WriteMenuItems bool   `json:"writeMenuItems"`
}

type Preset struct {
	Name     string            `json:"preset"`
	Saved    string            `json:"saved"`
	Radio    string            `json:"radio"`
	Settings map[string]string `json:"settings"`
}

var (
	dataDir   string
	radioLock sync.Mutex
	nameRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

func configPath() string { return filepath.Join(dataDir, "ic7610.config.json") }

func loadConfig() (Config, bool) {
	var c Config
	b, err := os.ReadFile(configPath())
	if err != nil || json.Unmarshal(b, &c) != nil || c.Host == "" {
		return c, false
	}
	return c, true
}

func loadPresets() []Preset {
	var out []Preset
	files, _ := filepath.Glob(filepath.Join(dataDir, "*.json"))
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		if !nameRe.MatchString(name) {
			continue // also skips ic7610.config.json and the example
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p Preset
		if json.Unmarshal(b, &p) != nil || len(p.Settings) == 0 {
			continue
		}
		p.Name = name
		out = append(out, p)
	}
	// phone first, then the rest by name
	sort.Slice(out, func(i, j int) bool {
		pi, pj := strings.EqualFold(out[i].Name, "phone"), strings.EqualFold(out[j].Name, "phone")
		if pi != pj {
			return pi
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// ---- what the page receives

type valueOut struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Text  string `json:"text"`
	State string `json:"state"` // "", "changed", "failed", "skipped", "unread"
	Note  string `json:"note,omitempty"`
}

type presetOut struct {
	Name   string `json:"name"`
	Saved  string `json:"saved"`
	Mode   string `json:"mode"`
	Audio  string `json:"audio"`
	Freq   string `json:"freq"`
	Active bool   `json:"active"`
}

type reply struct {
	OK         bool        `json:"ok"`
	Error      string      `json:"error,omitempty"`
	Message    string      `json:"message,omitempty"`
	Configured bool        `json:"configured"`
	Host       string      `json:"host"`
	User       string      `json:"user"`
	Radio      string      `json:"radio,omitempty"`
	Read       bool        `json:"read"` // values below come from the radio
	Freq       string      `json:"freq,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	Filter     string      `json:"filter,omitempty"`
	Audio      string      `json:"audio,omitempty"`
	Values     []valueOut  `json:"values"`
	Presets    []presetOut `json:"presets"`
}

func buildReply(cur map[string]string, rows []valueOut) reply {
	cfg, ok := loadConfig()
	rp := reply{OK: true, Configured: ok, Host: cfg.Host, User: cfg.User, Values: rows, Presets: []presetOut{}}
	if rp.Values == nil {
		rp.Values = []valueOut{}
	}
	if cur != nil {
		rp.Read = true
		if h := cur["freq"]; h != "" {
			rp.Freq = group(freqHz(h))
		}
		if h := cur["mode"]; h != "" {
			rp.Mode = modeText(h)
			rp.Filter = "FIL" + strings.TrimLeft(h[4:6], "0")
		}
		rp.Audio = audioSource(cur)
	}
	for _, p := range loadPresets() {
		po := presetOut{Name: p.Name, Saved: p.Saved}
		if h := p.Settings["mode"]; len(h) == 6 && items[0].Pattern.MatchString(h) {
			po.Mode = modeText(h)
		}
		po.Audio = audioSource(p.Settings)
		if h := p.Settings["freq"]; items[1].Pattern.MatchString(h) {
			po.Freq = group(freqHz(h))
		}
		if cur != nil {
			po.Active = true
			for k, want := range p.Settings {
				if k == "freq" {
					continue
				}
				if cur[k] != want {
					po.Active = false
					break
				}
			}
		}
		rp.Presets = append(rp.Presets, po)
	}
	return rp
}

func readAll(r *Radio) (map[string]string, []valueOut) {
	cur := map[string]string{}
	var rows []valueOut
	for _, it := range items {
		h, err := r.readItem(it)
		if err != nil {
			rows = append(rows, valueOut{Key: it.Key, Label: it.Label, Text: "?", State: "unread", Note: err.Error()})
			continue
		}
		cur[it.Key] = h
		rows = append(rows, valueOut{Key: it.Key, Label: it.Label, Text: it.format(h)})
	}
	return cur, rows
}

// withRadio opens a session, runs fn, and always logs out again.
func withRadio(fn func(r *Radio) reply) reply {
	cfg, ok := loadConfig()
	if !ok {
		rp := buildReply(nil, nil)
		rp.OK, rp.Error = false, "Enter the radio's network login first."
		return rp
	}
	radioLock.Lock()
	defer radioLock.Unlock()
	r, err := Connect(cfg)
	if err != nil {
		rp := buildReply(nil, nil)
		rp.OK, rp.Error = false, err.Error()
		return rp
	}
	defer r.Close()
	rp := fn(r)
	rp.Radio = r.Name
	return rp
}

func doRead() reply {
	return withRadio(func(r *Radio) reply {
		cur, rows := readAll(r)
		return buildReply(cur, rows)
	})
}

func doSave(name string) reply {
	return withRadio(func(r *Radio) reply {
		cur, rows := readAll(r)
		if len(cur) == 0 {
			rp := buildReply(cur, rows)
			rp.OK, rp.Error = false, "Could not read any setting from the radio; nothing saved."
			return rp
		}
		p := Preset{Name: name, Saved: time.Now().Format("2006-01-02 15:04:05"), Radio: r.Name, Settings: cur}
		b, _ := json.MarshalIndent(p, "", "  ")
		if err := os.WriteFile(filepath.Join(dataDir, name+".json"), append(b, '\n'), 0o644); err != nil {
			rp := buildReply(cur, rows)
			rp.OK, rp.Error = false, "Could not write the preset file: "+err.Error()
			return rp
		}
		rp := buildReply(cur, rows)
		rp.Message = fmt.Sprintf("Saved the radio's current settings as %s.", name)
		return rp
	})
}

func doLoad(name string, withFreq bool) reply {
	var preset *Preset
	for _, p := range loadPresets() {
		if p.Name == name {
			pp := p
			preset = &pp
		}
	}
	if preset == nil {
		rp := buildReply(nil, nil)
		rp.OK, rp.Error = false, fmt.Sprintf("There is no preset called %s.", name)
		return rp
	}
	cfg, _ := loadConfig()
	return withRadio(func(r *Radio) reply {
		state := map[string]string{}
		note := map[string]string{}
		failed := 0
		for _, it := range items {
			want := preset.Settings[it.Key]
			if want == "" || (it.FreqOnly && !withFreq) {
				continue
			}
			if it.Menu && !cfg.WriteMenuItems {
				state[it.Key], note[it.Key] = "skipped", "not written: writeMenuItems is off in the config file"
				continue
			}
			if !it.Pattern.MatchString(want) {
				state[it.Key], note[it.Key] = "failed", "bad value in the preset file"
				failed++
				continue
			}
			have, _ := r.readItem(it)
			if have == want {
				continue
			}
			if err := r.writeItem(it, want); err != nil {
				state[it.Key], note[it.Key] = "failed", "not set: "+err.Error()
				failed++
				continue
			}
			if now, _ := r.readItem(it); now != want {
				state[it.Key], note[it.Key] = "failed", "not set: the radio kept its old value"
				failed++
				continue
			}
			state[it.Key] = "changed"
		}
		cur, rows := readAll(r)
		changed := 0
		for i := range rows {
			if s := state[rows[i].Key]; s != "" && rows[i].State == "" {
				rows[i].State, rows[i].Note = s, note[rows[i].Key]
			}
			if rows[i].State == "changed" {
				changed++
			}
		}
		rp := buildReply(cur, rows)
		switch {
		case failed > 0:
			rp.OK, rp.Error = false, fmt.Sprintf("%s was only partly applied: %d setting(s) could not be set. They are marked below.", name, failed)
		case changed == 0:
			rp.Message = fmt.Sprintf("The radio was already set for %s.", name)
		default:
			rp.Message = fmt.Sprintf("The radio is set for %s. %d setting(s) changed.", name, changed)
		}
		return rp
	})
}

// ---- web server

var (
	pagesMu   sync.Mutex
	pagesOpen int
	pagesSeen bool
	lastPage  = time.Now()
)

// Only this machine's own page may call the API.
func guard(h func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != listenAddr && r.Host != "localhost:7610" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+listenAddr && o != "http://localhost:7610" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func sendJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func post(fn func(body map[string]any) reply) http.HandlerFunc {
	return guard(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		body := map[string]any{}
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
		sendJSON(w, fn(body))
	})
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return strings.TrimSpace(s)
}

func fail(msg string) reply {
	rp := buildReply(nil, nil)
	rp.OK, rp.Error = false, msg
	return rp
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Start()
}

func main() {
	exe, _ := os.Executable()
	dir := flag.String("dir", filepath.Dir(exe), "folder holding the presets and the login file")
	noBrowser := flag.Bool("no-browser", false, "do not open the web browser")
	readOnce := flag.Bool("read", false, "print the radio's settings in the terminal and exit (no panel)")
	flag.BoolVar(&allowBusy, "force", false, "connect even if the radio says another program holds its network connection")
	flag.Parse()
	dataDir = *dir

	if *readOnce {
		cfg, ok := loadConfig()
		if !ok {
			fmt.Fprintln(os.Stderr, "No login file in", dataDir)
			os.Exit(1)
		}
		r, err := Connect(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ERROR:", err)
			os.Exit(1)
		}
		if r.BusyWith != "" {
			fmt.Println("The radio reported another program connected:", r.BusyWith)
		}
		fmt.Printf("Connected to %s (CI-V address %02Xh)\n", r.Name, r.CivAddr)
		_, rows := readAll(r)
		for _, v := range rows {
			fmt.Printf("  %-26s %s %s\n", v.Label, v.Text, v.Note)
		}
		r.Close()
		return
	}
	url := "http://" + listenAddr + "/"

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		// Most likely already running: show the existing panel.
		if !*noBrowser {
			openBrowser(url)
		}
		fmt.Fprintln(os.Stderr, "Could not start (already running?):", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", guard(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(indexHTML)
	}))
	mux.HandleFunc("/api/state", guard(func(w http.ResponseWriter, r *http.Request) { sendJSON(w, buildReply(nil, nil)) }))
	mux.HandleFunc("/api/read", post(func(b map[string]any) reply { return doRead() }))
	mux.HandleFunc("/api/load", post(func(b map[string]any) reply {
		name := str(b, "name")
		if !nameRe.MatchString(name) {
			return fail("That preset name is not valid.")
		}
		withFreq, _ := b["freq"].(bool)
		return doLoad(name, withFreq)
	}))
	mux.HandleFunc("/api/save", post(func(b map[string]any) reply {
		name := str(b, "name")
		if !nameRe.MatchString(name) {
			return fail("Preset names may use letters, digits, - and _ only.")
		}
		return doSave(name)
	}))
	mux.HandleFunc("/api/config", post(func(b map[string]any) reply {
		old, _ := loadConfig()
		c := Config{Host: str(b, "host"), User: str(b, "user"), Password: str(b, "password"),
			ControlPort: 50001, CivAddress: "auto", WriteMenuItems: true}
		if c.Password == "" {
			c.Password = old.Password // left blank: keep the stored one
		}
		if c.Host == "" || c.User == "" || c.Password == "" {
			return fail("The address, user name and password are all needed.")
		}
		out, _ := json.MarshalIndent(c, "", "  ")
		if err := os.WriteFile(configPath(), append(out, '\n'), 0o600); err != nil {
			return fail("Could not write the login file: " + err.Error())
		}
		rp := buildReply(nil, nil)
		rp.Message = "Login saved."
		return rp
	}))
	mux.HandleFunc("/api/quit", post(func(b map[string]any) reply {
		go func() { time.Sleep(200 * time.Millisecond); os.Exit(0) }()
		return reply{OK: true}
	}))
	// The page keeps this request open; when no page is left, the program ends.
	mux.HandleFunc("/api/alive", guard(func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		pagesMu.Lock()
		pagesOpen++
		pagesSeen = true
		pagesMu.Unlock()
		defer func() {
			pagesMu.Lock()
			pagesOpen--
			lastPage = time.Now()
			pagesMu.Unlock()
		}()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			fmt.Fprint(w, ": ok\n\n")
			fl.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-t.C:
			}
		}
	}))

	go func() {
		for range time.Tick(time.Second) {
			pagesMu.Lock()
			idle := pagesOpen == 0 && time.Since(lastPage) > 6*time.Second
			seen := pagesSeen
			pagesMu.Unlock()
			// Quit once the panel has been closed, or if it never opened.
			if idle && (seen || (!*noBrowser && time.Since(lastPage) > 60*time.Second)) {
				radioLock.Lock() // let a running radio session finish and log out
				os.Exit(0)
			}
		}
	}()

	if !*noBrowser {
		openBrowser(url)
	}
	fmt.Println("IC-7610 presets panel:", url)
	if err := http.Serve(ln, mux); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
