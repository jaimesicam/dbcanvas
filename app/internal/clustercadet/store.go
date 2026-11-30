package clustercadet

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store is a learner's progress in DBCanvas's data folder: progress.json, attempts.jsonl,
// backups/ and settings.json in <data>/clustercadet/<profile>/. Only DBCanvas writes it, and
// it outlives every stack.
type Store struct {
	Dir string

	mu       sync.Mutex
	backedUp bool
	rev      int64
}

// MaxProgress is the largest progress.json accepted from the app.
const MaxProgress = 8 << 20

// keepBackups is how many old progress files are kept.
const keepBackups = 10

// NewStore opens (and creates) the profile's folder, readable by the user only.
func NewStore(dataDir, profile string) (*Store, error) {
	if profile == "" {
		profile = "default"
	}
	if !idRe.MatchString(profile) {
		return nil, fmt.Errorf("profile %q: use lowercase letters, digits and dashes", profile)
	}
	dir := filepath.Join(dataDir, "clustercadet", profile)
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o700); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.Dir, name) }

// Load reads progress.json and its revision. A missing file is a fresh start ("{}"). A
// file that is not JSON is moved aside, so it is never written over, and reported.
func (s *Store) Load() (json.RawMessage, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path("progress.json"))
	if errors.Is(err, os.ErrNotExist) {
		return json.RawMessage("{}"), 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var head struct {
		Rev int64 `json:"rev"`
	}
	if json.Unmarshal(b, &head) != nil {
		aside := s.path(fmt.Sprintf("progress.unreadable-%s.json", time.Now().Format("20060102-150405")))
		os.Rename(s.path("progress.json"), aside)
		return json.RawMessage("{}"), 0, fmt.Errorf("progress.json was not valid JSON; it was kept as %s and progress starts fresh", filepath.Base(aside))
	}
	s.rev = head.Rev
	return b, head.Rev, nil
}

// Save writes progress.json when rev is newer than what is on disk: to a temporary file,
// then renamed over, so a crash never leaves it half written. The first save of each
// DBCanvas run copies the old file to backups/ first.
func (s *Store) Save(raw json.RawMessage, rev int64) error {
	if len(raw) > MaxProgress {
		return fmt.Errorf("progress is %d bytes; the most accepted is %d", len(raw), MaxProgress)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("progress is not a JSON object: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev <= s.rev {
		return nil
	}
	if !s.backedUp {
		s.backup()
		s.backedUp = true
	}
	tmp, err := os.CreateTemp(s.Dir, ".progress-*.json")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	os.Chmod(tmp.Name(), 0o600)
	if err := os.Rename(tmp.Name(), s.path("progress.json")); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	s.rev = rev
	return nil
}

// Rev is the revision on disk.
func (s *Store) Rev() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

func (s *Store) backup() {
	b, err := os.ReadFile(s.path("progress.json"))
	if err != nil || len(b) == 0 {
		return
	}
	name := fmt.Sprintf("progress-%s.json", time.Now().Format("20060102-150405"))
	os.WriteFile(filepath.Join(s.Dir, "backups", name), b, 0o600)
	files, _ := filepath.Glob(filepath.Join(s.Dir, "backups", "progress-*.json"))
	sort.Strings(files)
	for len(files) > keepBackups {
		os.Remove(files[0])
		files = files[1:]
	}
}

// AppendEvents appends the app's events to attempts.jsonl, one JSON object per line, and
// returns the highest sequence number written.
func (s *Store) AppendEvents(events []json.RawMessage) (int64, error) {
	if len(events) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.path("attempts.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var b strings.Builder
	var max int64
	for _, ev := range events {
		var head struct {
			Seq int64 `json:"seq"`
		}
		if len(ev) > 64<<10 || json.Unmarshal(ev, &head) != nil {
			continue
		}
		var compact map[string]any
		json.Unmarshal(ev, &compact)
		line, _ := json.Marshal(compact)
		b.Write(line)
		b.WriteByte('\n')
		if head.Seq > max {
			max = head.Seq
		}
	}
	if _, err := f.WriteString(b.String()); err != nil {
		return 0, err
	}
	return max, nil
}
