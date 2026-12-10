package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// datagen_valkey.go — Valkey as a Data Generator target (F10): keys from a pattern, each a
// string, hash, list, set or sorted set, with values from the same generators as the
// scenarios and an optional TTL. This file turns a configuration into commands; the job
// that pipelines them to a node is datagen_valkey_run.go.

type dgValkeyField struct {
	Name string `json:"name"`
	Gen  string `json:"gen"`
}

type dgValkeyConfig struct {
	DB         int    `json:"db"`         // the logical database, 0–15
	KeyPattern string `json:"keyPattern"` // user:{n}, session:{uuid}, cache:{word}:{int}
	Count      int64  `json:"count"`
	Start      int64  `json:"start"` // the first {n} (default 1)
	Type       string `json:"type"`  // string | hash | list | set | zset
	// string: the value's generator; list, set, zset: each member's.
	Value  string          `json:"value"`
	Size   int             `json:"size"`   // bytes, for the "bytes" generator
	Fields []dgValkeyField `json:"fields"` // hash
	// list, set, zset: how many members, and a sorted set's scores.
	MinLen   int     `json:"minLen"`
	MaxLen   int     `json:"maxLen"`
	ScoreMin float64 `json:"scoreMin"`
	ScoreMax float64 `json:"scoreMax"`
	// A TTL in seconds, drawn between the two (0: none).
	TTLMin  int64 `json:"ttlMin"`
	TTLMax  int64 `json:"ttlMax"`
	Seed    int64 `json:"seed"`
	Batch   int   `json:"batch"`   // keys per pipeline
	Threads int   `json:"threads"` // connections
}

var dgValkeyGens = map[string]bool{"word": true, "sentence": true, "paragraph": true, "firstname": true, "lastname": true, "fullname": true,
	"email": true, "int": true, "decimal": true, "uuid": true, "json": true, "timestamp": true, "bool": true, "bytes": true, "city": true}

var reKeyToken = regexp.MustCompile(`\{(n|uuid|word|int)\}`)

const dgValkeyMaxCount = 100_000_000

func (cfg *dgValkeyConfig) validate() error {
	if cfg.DB < 0 || cfg.DB > 15 {
		return inputErr("db must be between 0 and 15")
	}
	if strings.TrimSpace(cfg.KeyPattern) == "" || len(cfg.KeyPattern) > 200 {
		return inputErr("keyPattern is required (up to 200 characters), such as user:{n}")
	}
	if cfg.Count < 1 || cfg.Count > dgValkeyMaxCount {
		return inputErr("count must be between 1 and %s", fmtInt(dgValkeyMaxCount))
	}
	if cfg.Start == 0 {
		cfg.Start = 1
	}
	switch cfg.Type {
	case "":
		cfg.Type = "string"
	case "string", "hash", "list", "set", "zset":
	default:
		return inputErr("type is string, hash, list, set or zset")
	}
	if cfg.Value == "" {
		cfg.Value = map[string]string{"string": "sentence", "list": "word", "set": "word", "zset": "word"}[cfg.Type]
	}
	if cfg.Type != "hash" && !dgValkeyGens[cfg.Value] {
		return inputErr("value %q is not a generator (word, sentence, paragraph, firstname, lastname, fullname, email, city, int, decimal, uuid, json, timestamp, bool, bytes)", cfg.Value)
	}
	if cfg.Type == "hash" {
		if len(cfg.Fields) == 0 {
			cfg.Fields = []dgValkeyField{{"name", "fullname"}, {"email", "email"}, {"city", "city"}, {"visits", "int"}, {"updated", "timestamp"}}
		}
		if len(cfg.Fields) > 100 {
			return inputErr("a hash takes up to 100 fields")
		}
		for _, f := range cfg.Fields {
			if f.Name == "" || !dgValkeyGens[f.Gen] {
				return inputErr("hash field %q: a name and a generator", f.Name)
			}
		}
	}
	if cfg.Size == 0 {
		cfg.Size = 64
	}
	if cfg.Size < 1 || cfg.Size > 1<<20 {
		return inputErr("size is 1 byte to 1 MiB")
	}
	if cfg.MinLen == 0 && cfg.MaxLen == 0 {
		cfg.MinLen, cfg.MaxLen = 3, 10
	}
	if cfg.MinLen < 1 || cfg.MaxLen < cfg.MinLen || cfg.MaxLen > 10000 {
		return inputErr("minLen and maxLen: 1 to 10,000 members, min first")
	}
	if cfg.ScoreMin == 0 && cfg.ScoreMax == 0 {
		cfg.ScoreMax = 1000
	}
	if cfg.ScoreMax < cfg.ScoreMin {
		return inputErr("scoreMin is above scoreMax")
	}
	if cfg.TTLMin < 0 || cfg.TTLMax < cfg.TTLMin || cfg.TTLMax > 10*365*86400 {
		return inputErr("ttlMin and ttlMax: seconds, 0 (none) up to 10 years, min first")
	}
	if cfg.TTLMax > 0 && cfg.TTLMin == 0 {
		cfg.TTLMin = 1
	}
	if cfg.Batch == 0 {
		cfg.Batch = 500
	}
	if cfg.Batch < 1 || cfg.Batch > 10000 {
		return inputErr("batch is 1 to 10,000 keys per pipeline")
	}
	if cfg.Threads == 0 {
		cfg.Threads = 4
	}
	if cfg.Threads < 1 || cfg.Threads > dgMaxThreads {
		return inputErr("threads must be between 1 and %d", dgMaxThreads)
	}
	return nil
}

// valkeyValue is one generated value. who is the key's person, so a hash's name and email
// belong to one person (nil: a new one each time, for the members of a collection).
func valkeyValue(r *randSrc, gen string, size int, now time.Time, who *personRec) string {
	person := func() personRec {
		if who != nil {
			return *who
		}
		return r.person()
	}
	switch gen {
	case "word":
		return pick(r.Rand, words)
	case "sentence":
		return sentence(r.Rand, 4, 12)
	case "paragraph":
		return paragraph(r.Rand, 2, 5)
	case "firstname":
		return person().First
	case "lastname":
		return person().Last
	case "fullname":
		p := person()
		return p.First + " " + p.Last
	case "email":
		p := person()
		return emailAt(p, int64(r.Intn(1_000_000)), sampleDomain(r.Rand))
	case "city":
		return pick(r.Rand, cities)
	case "int":
		return strconv.Itoa(r.Intn(100000))
	case "decimal":
		return strconv.FormatFloat(math.Round(r.Float64()*100000)/100, 'f', 2, 64)
	case "uuid":
		return randUUID(r.Rand)
	case "timestamp":
		return r.recent(now.AddDate(-1, 0, 0), now).UTC().Format(time.RFC3339)
	case "bool":
		return strconv.FormatBool(r.Intn(2) == 0)
	case "json":
		p := person()
		b, _ := json.Marshal(map[string]any{"id": r.Intn(1_000_000), "name": p.First + " " + p.Last, "active": r.Intn(2) == 0, "score": r.Intn(1000)})
		return string(b)
	case "bytes":
		b := make([]byte, size)
		const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		for i := range b {
			b[i] = alphabet[r.Intn(len(alphabet))]
		}
		return string(b)
	}
	return ""
}

// valkeyKey is the i-th key (from 0).
func (cfg *dgValkeyConfig) valkeyKey(r *randSrc, i int64) string {
	return reKeyToken.ReplaceAllStringFunc(cfg.KeyPattern, func(t string) string {
		switch t {
		case "{n}":
			return strconv.FormatInt(cfg.Start+i, 10)
		case "{uuid}":
			return randUUID(r.Rand)
		case "{word}":
			return pick(r.Rand, words)
		}
		return strconv.Itoa(r.Intn(1_000_000))
	})
}

// valkeyCommands are the commands that write the i-th key: a collection is deleted first,
// so its members are exactly the generated ones, then written, then given its TTL.
func (cfg *dgValkeyConfig) valkeyCommands(r *randSrc, i int64, now time.Time) [][]string {
	key := cfg.valkeyKey(r, i)
	var ttl int64
	if cfg.TTLMax > 0 {
		ttl = cfg.TTLMin + r.Int63n(cfg.TTLMax-cfg.TTLMin+1)
	}
	n := cfg.MinLen + r.Intn(cfg.MaxLen-cfg.MinLen+1)
	// A set keeps each member once: a member drawn again (a small word list) gets a suffix,
	// so a key has as many members as it was given.
	seen := map[string]bool{}
	member := func() string {
		v := valkeyValue(r, cfg.Value, cfg.Size, now, nil)
		if cfg.Type == "list" {
			return v
		}
		for k := 2; seen[v]; k++ {
			v = strings.TrimSuffix(v, ":"+strconv.Itoa(k-1)) + ":" + strconv.Itoa(k)
		}
		seen[v] = true
		return v
	}
	var out [][]string
	switch cfg.Type {
	case "string":
		c := []string{"SET", key, valkeyValue(r, cfg.Value, cfg.Size, now, nil)}
		if ttl > 0 {
			c = append(c, "EX", strconv.FormatInt(ttl, 10))
		}
		return [][]string{c}
	case "hash":
		c := []string{"HSET", key}
		p := r.person()
		for _, f := range cfg.Fields {
			c = append(c, f.Name, valkeyValue(r, f.Gen, cfg.Size, now, &p))
		}
		out = [][]string{{"DEL", key}, c}
	case "list", "set":
		c := []string{map[string]string{"list": "RPUSH", "set": "SADD"}[cfg.Type], key}
		for k := 0; k < n; k++ {
			c = append(c, member())
		}
		out = [][]string{{"DEL", key}, c}
	case "zset":
		c := []string{"ZADD", key}
		for k := 0; k < n; k++ {
			score := cfg.ScoreMin + r.Float64()*(cfg.ScoreMax-cfg.ScoreMin)
			c = append(c, strconv.FormatFloat(math.Round(score*100)/100, 'f', -1, 64), member())
		}
		out = [][]string{{"DEL", key}, c}
	}
	if ttl > 0 {
		out = append(out, []string{"EXPIRE", key, strconv.FormatInt(ttl, 10)})
	}
	return out
}

// valkeyCommandText shows a command as it would be typed, for the preview.
func valkeyCommandText(c []string) string {
	parts := make([]string, len(c))
	for i, a := range c {
		if i > 0 && (a == "" || strings.ContainsAny(a, " \"'\t\n")) {
			a = strconv.Quote(a)
		}
		parts[i] = a
	}
	return strings.Join(parts, " ")
}

func (cfg *dgValkeyConfig) String() string {
	return fmt.Sprintf("%s keys %s (%s)", fmtInt(cfg.Count), cfg.KeyPattern, cfg.Type)
}
