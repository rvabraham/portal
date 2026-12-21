package terminal

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/restore"
)

// OSC7501QueryReply is the exact captured response to `ESC ] 7501 ; ? ST`.
const OSC7501QueryReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

var validOSC7501States = map[string]bool{
	"idle":    true,
	"working": true,
	"done":    true,
	"blocked": true,
	"error":   true,
	"clear":   true,
}

var validOSC7501Kinds = map[string]bool{
	"permission": true,
	"question":   true,
	"auth":       true,
}

// ProgramStatusEntry is one active OSC 7501 record.
type ProgramStatusEntry struct {
	ID           string `json:"id"`
	State        string `json:"state,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Progress     *int   `json:"progress,omitempty"`
	App          string `json:"app,omitempty"`
	EffectiveApp string `json:"effective_app,omitempty"`
	Title        string `json:"title,omitempty"`
	Message      string `json:"message,omitempty"`
	ReportedAt   string `json:"reported_at,omitempty"`
}

// ProgramStatusStore holds hierarchical OSC 7501 records with inheritance.
type ProgramStatusStore struct {
	mu      sync.Mutex
	records map[string]*ProgramStatusEntry
}

func NewProgramStatusStore() *ProgramStatusStore {
	return &ProgramStatusStore{records: map[string]*ProgramStatusEntry{}}
}

// HandlePayload processes the body after "ESC]7501;".
// Returns (reply, changedEntries, removedIDs).
func (s *ProgramStatusStore) HandlePayload(body string) (reply string, changed []ProgramStatusEntry, removed []string) {
	if body == "?" {
		return OSC7501QueryReply, nil, nil
	}
	// Parse colon-separated key=value pairs.
	kv := map[string]string{}
	for _, part := range strings.Split(body, ":") {
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		k := part[:eq]
		v := part[eq+1:]
		kv[k] = v
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id := kv["id"]
	state := kv["state"]

	// Explicit or bare clear.
	if state == "clear" {
		if id == "" {
			for k := range s.records {
				removed = append(removed, k)
			}
			s.records = map[string]*ProgramStatusEntry{}
		} else {
			if _, ok := s.records[id]; ok {
				delete(s.records, id)
				removed = append(removed, id)
			}
		}
		sort.Strings(removed)
		return "", nil, removed
	}

	// Validate state & kind; malformed pairs are skipped without disturbing others.
	if state != "" && !validOSC7501States[state] {
		return "", nil, nil
	}
	kind := kv["kind"]
	if kind != "" && !validOSC7501Kinds[kind] {
		return "", nil, nil
	}
	if len(kv) == 0 {
		return "", nil, nil
	}

	rec := &ProgramStatusEntry{
		ID:         id,
		State:      state,
		Kind:       kind,
		App:        kv["app"],
		Title:      decodeOSCValue(kv["title"]),
		Message:    decodeOSCValue(kv["msg"]),
		ReportedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if pStr, ok := kv["progress"]; ok && pStr != "" {
		if p, err := strconv.Atoi(pStr); err == nil && p >= 0 && p <= 100 {
			rec.Progress = &p
		}
	}
	if prev, ok := s.records[id]; ok {
		if rec.State == "" {
			rec.State = prev.State
		}
		if rec.App == "" {
			rec.App = prev.App
		}
	}
	s.records[id] = rec
	s.recomputeEffectiveAppsLocked()
	changed = append(changed, *s.records[id])
	return "", changed, nil
}

// List returns records sorted by id (root first, parents before children).
func (s *ProgramStatusStore) List() []ProgramStatusEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recomputeEffectiveAppsLocked()
	out := make([]ProgramStatusEntry, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == "" {
			return out[j].ID != ""
		}
		if out[j].ID == "" {
			return false
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *ProgramStatusStore) recomputeEffectiveAppsLocked() {
	for id, rec := range s.records {
		if rec.App != "" {
			rec.EffectiveApp = rec.App
			continue
		}
		eff := ""
		// Walk nearest parent prefixes (e.g. "build/test" -> "build" -> "").
		cur := id
		for cur != "" {
			slash := strings.LastIndexByte(cur, '/')
			if slash < 0 {
				cur = ""
			} else {
				cur = cur[:slash]
			}
			if parent, ok := s.records[cur]; ok && parent.App != "" {
				eff = parent.App
				break
			}
		}
		rec.EffectiveApp = eff
	}
}

func decodeOSCValue(v string) string {
	if v == "" {
		return ""
	}
	// Try base64url/standard first if prefixed or decodable; fall back to raw.
	if b, err := base64.StdEncoding.DecodeString(v); err == nil && isPrintableUTF8(b) {
		return string(b)
	}
	if b, err := base64.RawStdEncoding.DecodeString(v); err == nil && isPrintableUTF8(b) {
		return string(b)
	}
	return v
}

func isPrintableUTF8(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' {
			return false
		}
		if c == 0x7f {
			return false
		}
	}
	return true
}

// ProgramResumeOwner identifies the process that sent an OSC 7577 report.
type ProgramResumeOwner struct {
	PID  int    `json:"pid"`
	Name string `json:"name,omitempty"`
}

// ProgramResumeRecord is one verified OSC 7577 program resume entry.
type ProgramResumeRecord struct {
	Owner           ProgramResumeOwner `json:"owner"`
	Program         string             `json:"program,omitempty"`
	Cwd             string             `json:"cwd,omitempty"`
	ReportedAt      string             `json:"reported_at,omitempty"`
	Chosen          bool               `json:"chosen,omitempty"`
	Command         []string           `json:"command,omitempty"`
	Trusted         bool               `json:"trusted,omitempty"`
	Rule            string             `json:"rule,omitempty"`
	ProgramPath     string             `json:"program_path,omitempty"`
	Env             []string           `json:"env,omitempty"`
	UntrustedReason string             `json:"untrusted_reason,omitempty"`
}

// ProgramResumeStore stores authenticated OSC 7577 records keyed by PID.
type ProgramResumeStore struct {
	mu      sync.Mutex
	token   string
	engine  *restore.Engine
	records map[int]*ProgramResumeRecord
}

func NewProgramResumeStore(token string, engine *restore.Engine) *ProgramResumeStore {
	if engine == nil {
		engine = restore.NewEngine(true)
	}
	return &ProgramResumeStore{
		token:   token,
		engine:  engine,
		records: map[int]*ProgramResumeRecord{},
	}
}

// VerifyOSC7577MAC checks whether mac matches the HMAC-SHA256 (or raw SHA256
// hex) over canonicalBody using token.
func VerifyOSC7577MAC(token, canonicalBody, mac string) bool {
	if token == "" || mac == "" {
		return false
	}
	hm := hmac.New(sha256.New, []byte(token))
	hm.Write([]byte(canonicalBody))
	sum := hm.Sum(nil)
	expHex := hex.EncodeToString(sum)
	expB64 := base64.RawURLEncoding.EncodeToString(sum)
	expB64Std := base64.StdEncoding.EncodeToString(sum)
	macLower := strings.ToLower(mac)
	if subtle.ConstantTimeCompare([]byte(macLower), []byte(expHex)) == 1 {
		return true
	}
	if subtle.ConstantTimeCompare([]byte(mac), []byte(expB64)) == 1 {
		return true
	}
	if subtle.ConstantTimeCompare([]byte(mac), []byte(expB64Std)) == 1 {
		return true
	}
	return false
}

// ComputeOSC7577MAC produces the hex HMAC-SHA256 for canonicalBody using token.
func ComputeOSC7577MAC(token, canonicalBody string) string {
	hm := hmac.New(sha256.New, []byte(token))
	hm.Write([]byte(canonicalBody))
	return hex.EncodeToString(hm.Sum(nil))
}

// HandlePayload parses an OSC 7577 report body. Returns changed=true when a
// valid authenticated report updated or cleared the store. Wrong MACs are
// silently ignored and leave existing records intact.
func (s *ProgramResumeStore) HandlePayload(body string, env map[string]string) bool {
	if body == "" {
		return false
	}
	// Support both JSON body and semicolon/colon key=value format.
	var (
		pid     int
		name    string
		program string
		cwd     string
		repTime string
		command []string
		clear   bool
		mac     string
		canon   string
	)
	if strings.HasPrefix(body, "{") {
		var msg struct {
			PID     int      `json:"pid"`
			Name    string   `json:"name"`
			Program string   `json:"program"`
			Cwd     string   `json:"cwd"`
			Time    string   `json:"time"`
			Command []string `json:"command"`
			Clear   int      `json:"clear"`
			MAC     string   `json:"mac"`
		}
		if err := json.Unmarshal([]byte(body), &msg); err != nil {
			return false
		}
		pid, name, program, cwd, repTime, command, clear, mac =
			msg.PID, msg.Name, msg.Program, msg.Cwd, msg.Time, msg.Command, msg.Clear != 0, msg.MAC
		canon = stripJSONMACField(body)
	} else {
		sep := ":"
		if strings.Contains(body, ";") && !strings.Contains(body, ":") {
			sep = ";"
		}
		var canonParts []string
		for _, part := range strings.Split(body, sep) {
			if part == "" {
				continue
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			k, v := part[:eq], part[eq+1:]
			if k == "mac" {
				mac = v
				continue
			}
			canonParts = append(canonParts, part)
			switch k {
			case "pid":
				pid, _ = strconv.Atoi(v)
			case "name":
				name = v
			case "program":
				program = v
			case "cwd":
				cwd = decodeOSCValue(v)
			case "time":
				repTime = v
			case "clear":
				clear = v == "1" || strings.EqualFold(v, "true")
			case "cmd", "command":
				if dec, err := base64.StdEncoding.DecodeString(v); err == nil {
					var arr []string
					if json.Unmarshal(dec, &arr) == nil {
						command = arr
					}
				} else if dec, err := base64.RawURLEncoding.DecodeString(v); err == nil {
					var arr []string
					if json.Unmarshal(dec, &arr) == nil {
						command = arr
					}
				} else {
					command = strings.Fields(v)
				}
			}
		}
		canon = strings.Join(canonParts, sep)
	}

	if !VerifyOSC7577MAC(s.token, canon, mac) {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if clear {
		if _, existed := s.records[pid]; existed {
			delete(s.records, pid)
			s.recomputeChosenLocked()
			return true
		}
		return false
	}
	if repTime == "" {
		repTime = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if program == "" && len(command) > 0 {
		program = command[0]
	}
	v := s.engine.Evaluate(program, command, env)
	rec := &ProgramResumeRecord{
		Owner:      ProgramResumeOwner{PID: pid, Name: name},
		Program:    program,
		Cwd:        cwd,
		ReportedAt: repTime,
		Command:    command,
	}
	if v.Trusted {
		rec.Trusted = true
		rec.Rule = v.Rule
		rec.ProgramPath = v.ProgramPath
		rec.Env = v.KeptEnv
	} else {
		rec.UntrustedReason = v.UntrustedReason
	}
	s.records[pid] = rec
	s.recomputeChosenLocked()
	return true
}

func stripJSONMACField(raw string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw
	}
	delete(m, "mac")
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(bytes.TrimSpace(m[k]))
	}
	b.WriteByte('}')
	return b.String()
}

func (s *ProgramResumeStore) recomputeChosenLocked() {
	var pids []int
	for pid := range s.records {
		pids = append(pids, pid)
		s.records[pid].Chosen = false
	}
	if len(pids) == 0 {
		return
	}
	sort.Ints(pids)
	// Prefer the newest trusted record, else newest record overall.
	chosenPID := pids[len(pids)-1]
	for i := len(pids) - 1; i >= 0; i-- {
		if s.records[pids[i]].Trusted {
			chosenPID = pids[i]
			break
		}
	}
	s.records[chosenPID].Chosen = true
}

// List returns all records; if redactCommand is true, Command is omitted (for events).
func (s *ProgramResumeStore) List(redactCommand bool) []ProgramResumeRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pids []int
	for pid := range s.records {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	out := make([]ProgramResumeRecord, 0, len(pids))
	for _, pid := range pids {
		rec := *s.records[pid]
		if redactCommand {
			rec.Command = nil
		}
		out = append(out, rec)
	}
	return out
}

// Chosen returns the chosen record, if any.
func (s *ProgramResumeStore) Chosen() (ProgramResumeRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.Chosen {
			return *r, true
		}
	}
	return ProgramResumeRecord{}, false
}

// OSCScanner extracts OSC 7501 and OSC 7577 sequences from a raw byte stream,
// handling sequences split arbitrarily across read chunks.
type OSCScanner struct {
	state   int // 0=ground, 1=sawESC, 2=inOSC, 3=inOSCSawESC
	buf     bytes.Buffer
	OnOSC   func(num int, body string)
}

func (sc *OSCScanner) Feed(chunk []byte) {
	for _, c := range chunk {
		switch sc.state {
		case 0: // ground
			if c == 0x1b {
				sc.state = 1
			}
		case 1: // saw ESC
			if c == ']' {
				sc.buf.Reset()
				sc.state = 2
			} else if c == 0x1b {
				sc.state = 1
			} else {
				sc.state = 0
			}
		case 2: // inside OSC
			if c == 0x07 { // BEL terminator
				sc.dispatch()
				sc.state = 0
			} else if c == 0x1b {
				sc.state = 3
			} else if sc.buf.Len() < 65536 {
				sc.buf.WriteByte(c)
			} else {
				sc.state = 0
			}
		case 3: // inside OSC, saw ESC
			if c == '\\' { // ST terminator
				sc.dispatch()
				sc.state = 0
			} else if c == ']' {
				sc.buf.Reset()
				sc.state = 2
			} else {
				sc.state = 0
			}
		}
	}
}

func (sc *OSCScanner) dispatch() {
	raw := sc.buf.String()
	sc.buf.Reset()
	semi := strings.IndexByte(raw, ';')
	if semi <= 0 {
		return
	}
	num, err := strconv.Atoi(raw[:semi])
	if err != nil {
		return
	}
	if (num == 7501 || num == 7577) && sc.OnOSC != nil {
		sc.OnOSC(num, raw[semi+1:])
	}
}
