package pricing

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ModelPrice defines per-million-token (MTok) USD rates for a model.
type ModelPrice struct {
	Name                string  `json:"name"`
	Provider            string  `json:"provider"`
	InputPerMTok        float64 `json:"input_per_mtok"`
	CacheWrite5mPerMTok float64 `json:"cache_write_5m_per_mtok"`
	CacheWrite1hPerMTok float64 `json:"cache_write_1h_per_mtok"`
	CacheReadPerMTok    float64 `json:"cache_read_per_mtok"`
	OutputPerMTok       float64 `json:"output_per_mtok"`
	DefaultTTLSeconds   int     `json:"default_ttl_seconds"`
	Source              string  `json:"source,omitempty"`
}

// Table holds canonical pricing entries and alias prefixes.
type Table struct {
	entries []ModelPrice
	exact   map[string]ModelPrice
}

// DefaultTable returns transparent public API pricing (USD per 1M tokens)
// for Anthropic Claude and OpenAI / Codex models. Users can override or extend
// any model via --pricing <file.json>.
func DefaultTable() *Table {
	defaults := []ModelPrice{
		// Anthropic Claude 4.5 / 4.6 family (public API list rates:
		// 5m cache write = 1.25x input, 1h cache write = 2.0x input, cache read = 0.1x input).
		{
			Name:                "claude-opus-4-6",
			Provider:            "anthropic",
			InputPerMTok:        5.00,
			CacheWrite5mPerMTok: 6.25,
			CacheWrite1hPerMTok: 10.00,
			CacheReadPerMTok:    0.50,
			OutputPerMTok:       25.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-opus-4-5",
			Provider:            "anthropic",
			InputPerMTok:        5.00,
			CacheWrite5mPerMTok: 6.25,
			CacheWrite1hPerMTok: 10.00,
			CacheReadPerMTok:    0.50,
			OutputPerMTok:       25.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-opus-4-1",
			Provider:            "anthropic",
			InputPerMTok:        15.00,
			CacheWrite5mPerMTok: 18.75,
			CacheWrite1hPerMTok: 30.00,
			CacheReadPerMTok:    1.50,
			OutputPerMTok:       75.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-opus-4",
			Provider:            "anthropic",
			InputPerMTok:        15.00,
			CacheWrite5mPerMTok: 18.75,
			CacheWrite1hPerMTok: 30.00,
			CacheReadPerMTok:    1.50,
			OutputPerMTok:       75.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-sonnet-4-6",
			Provider:            "anthropic",
			InputPerMTok:        3.00,
			CacheWrite5mPerMTok: 3.75,
			CacheWrite1hPerMTok: 6.00,
			CacheReadPerMTok:    0.30,
			OutputPerMTok:       15.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-sonnet-4-5",
			Provider:            "anthropic",
			InputPerMTok:        3.00,
			CacheWrite5mPerMTok: 3.75,
			CacheWrite1hPerMTok: 6.00,
			CacheReadPerMTok:    0.30,
			OutputPerMTok:       15.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-sonnet-4",
			Provider:            "anthropic",
			InputPerMTok:        3.00,
			CacheWrite5mPerMTok: 3.75,
			CacheWrite1hPerMTok: 6.00,
			CacheReadPerMTok:    0.30,
			OutputPerMTok:       15.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-3-7-sonnet",
			Provider:            "anthropic",
			InputPerMTok:        3.00,
			CacheWrite5mPerMTok: 3.75,
			CacheWrite1hPerMTok: 6.00,
			CacheReadPerMTok:    0.30,
			OutputPerMTok:       15.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-3-5-sonnet",
			Provider:            "anthropic",
			InputPerMTok:        3.00,
			CacheWrite5mPerMTok: 3.75,
			CacheWrite1hPerMTok: 6.00,
			CacheReadPerMTok:    0.30,
			OutputPerMTok:       15.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-haiku-4-5",
			Provider:            "anthropic",
			InputPerMTok:        1.00,
			CacheWrite5mPerMTok: 1.25,
			CacheWrite1hPerMTok: 2.00,
			CacheReadPerMTok:    0.10,
			OutputPerMTok:       5.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},
		{
			Name:                "claude-3-5-haiku",
			Provider:            "anthropic",
			InputPerMTok:        0.80,
			CacheWrite5mPerMTok: 1.00,
			CacheWrite1hPerMTok: 1.60,
			CacheReadPerMTok:    0.08,
			OutputPerMTok:       4.00,
			DefaultTTLSeconds:   300,
			Source:              "Anthropic public API pricing",
		},

		// OpenAI GPT-5 / o3 / o4 / Codex family (no separate cache-write fee;
		// cache misses pay standard input rate, cache hits pay discounted cached input rate).
		{
			Name:                "gpt-5.3-codex",
			Provider:            "openai",
			InputPerMTok:        1.75,
			CacheWrite5mPerMTok: 1.75,
			CacheWrite1hPerMTok: 1.75,
			CacheReadPerMTok:    0.175,
			OutputPerMTok:       14.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5.2-codex",
			Provider:            "openai",
			InputPerMTok:        1.75,
			CacheWrite5mPerMTok: 1.75,
			CacheWrite1hPerMTok: 1.75,
			CacheReadPerMTok:    0.175,
			OutputPerMTok:       14.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5.2",
			Provider:            "openai",
			InputPerMTok:        1.75,
			CacheWrite5mPerMTok: 1.75,
			CacheWrite1hPerMTok: 1.75,
			CacheReadPerMTok:    0.175,
			OutputPerMTok:       14.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5.1-codex",
			Provider:            "openai",
			InputPerMTok:        1.25,
			CacheWrite5mPerMTok: 1.25,
			CacheWrite1hPerMTok: 1.25,
			CacheReadPerMTok:    0.125,
			OutputPerMTok:       10.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5.1",
			Provider:            "openai",
			InputPerMTok:        1.25,
			CacheWrite5mPerMTok: 1.25,
			CacheWrite1hPerMTok: 1.25,
			CacheReadPerMTok:    0.125,
			OutputPerMTok:       10.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5-codex",
			Provider:            "openai",
			InputPerMTok:        1.25,
			CacheWrite5mPerMTok: 1.25,
			CacheWrite1hPerMTok: 1.25,
			CacheReadPerMTok:    0.125,
			OutputPerMTok:       10.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5-mini",
			Provider:            "openai",
			InputPerMTok:        0.25,
			CacheWrite5mPerMTok: 0.25,
			CacheWrite1hPerMTok: 0.25,
			CacheReadPerMTok:    0.025,
			OutputPerMTok:       2.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5-nano",
			Provider:            "openai",
			InputPerMTok:        0.05,
			CacheWrite5mPerMTok: 0.05,
			CacheWrite1hPerMTok: 0.05,
			CacheReadPerMTok:    0.005,
			OutputPerMTok:       0.40,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-5",
			Provider:            "openai",
			InputPerMTok:        1.25,
			CacheWrite5mPerMTok: 1.25,
			CacheWrite1hPerMTok: 1.25,
			CacheReadPerMTok:    0.125,
			OutputPerMTok:       10.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "codex-mini-latest",
			Provider:            "openai",
			InputPerMTok:        1.50,
			CacheWrite5mPerMTok: 1.50,
			CacheWrite1hPerMTok: 1.50,
			CacheReadPerMTok:    0.375,
			OutputPerMTok:       6.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "o3",
			Provider:            "openai",
			InputPerMTok:        2.00,
			CacheWrite5mPerMTok: 2.00,
			CacheWrite1hPerMTok: 2.00,
			CacheReadPerMTok:    0.50,
			OutputPerMTok:       8.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "o4-mini",
			Provider:            "openai",
			InputPerMTok:        1.10,
			CacheWrite5mPerMTok: 1.10,
			CacheWrite1hPerMTok: 1.10,
			CacheReadPerMTok:    0.275,
			OutputPerMTok:       4.40,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-4.1",
			Provider:            "openai",
			InputPerMTok:        2.00,
			CacheWrite5mPerMTok: 2.00,
			CacheWrite1hPerMTok: 2.00,
			CacheReadPerMTok:    0.50,
			OutputPerMTok:       8.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
		{
			Name:                "gpt-4o",
			Provider:            "openai",
			InputPerMTok:        2.50,
			CacheWrite5mPerMTok: 2.50,
			CacheWrite1hPerMTok: 2.50,
			CacheReadPerMTok:    1.25,
			OutputPerMTok:       10.00,
			DefaultTTLSeconds:   300,
			Source:              "OpenAI public API pricing",
		},
	}

	t := &Table{
		exact: make(map[string]ModelPrice, len(defaults)),
	}
	for _, m := range defaults {
		t.upsert(m)
	}
	t.sortEntries()
	return t
}

// LoadOverridesFile loads a JSON pricing override file and merges it on top of
// the default pricing table. Supports either a JSON array of ModelPrice or a
// map of model name -> ModelPrice.
func LoadOverridesFile(path string) (*Table, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read pricing file: %w", err)
	}
	return LoadOverridesJSON(raw)
}

// LoadOverridesJSON parses JSON pricing overrides onto DefaultTable.
func LoadOverridesJSON(raw []byte) (*Table, error) {
	t := DefaultTable()
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("pricing file is empty")
	}

	var overrides []ModelPrice
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &overrides); err != nil {
			return nil, fmt.Errorf("parse pricing array: %w", err)
		}
	} else {
		var byName map[string]ModelPrice
		if err := json.Unmarshal(raw, &byName); err != nil {
			return nil, fmt.Errorf("parse pricing map: %w", err)
		}
		for name, p := range byName {
			if p.Name == "" {
				p.Name = name
			}
			overrides = append(overrides, p)
		}
	}

	for _, m := range overrides {
		if strings.TrimSpace(m.Name) == "" {
			return nil, fmt.Errorf("pricing entry missing model name")
		}
		if m.InputPerMTok < 0 || m.CacheWrite5mPerMTok < 0 || m.CacheWrite1hPerMTok < 0 || m.CacheReadPerMTok < 0 || m.OutputPerMTok < 0 {
			return nil, fmt.Errorf("negative pricing rate for model %q", m.Name)
		}
		if m.CacheWrite5mPerMTok == 0 && m.InputPerMTok > 0 {
			m.CacheWrite5mPerMTok = m.InputPerMTok
		}
		if m.CacheWrite1hPerMTok == 0 && m.CacheWrite5mPerMTok > 0 {
			m.CacheWrite1hPerMTok = m.CacheWrite5mPerMTok
		}
		if m.DefaultTTLSeconds <= 0 {
			m.DefaultTTLSeconds = 300
		}
		if m.Provider == "" {
			m.Provider = inferProvider(m.Name)
		}
		if m.Source == "" {
			m.Source = "user override (--pricing)"
		}
		t.upsert(m)
	}
	t.sortEntries()
	return t, nil
}

func (t *Table) upsert(m ModelPrice) {
	key := normalizeModelKey(m.Name)
	t.exact[key] = m
	for i := range t.entries {
		if normalizeModelKey(t.entries[i].Name) == key {
			t.entries[i] = m
			return
		}
	}
	t.entries = append(t.entries, m)
}

func (t *Table) sortEntries() {
	// Sort longest name first so prefix matching always chooses the most specific model.
	sort.Slice(t.entries, func(i, j int) bool {
		if len(t.entries[i].Name) != len(t.entries[j].Name) {
			return len(t.entries[i].Name) > len(t.entries[j].Name)
		}
		return t.entries[i].Name < t.entries[j].Name
	})
}

// All returns all configured models sorted alphabetically by name.
func (t *Table) All() []ModelPrice {
	out := make([]ModelPrice, len(t.entries))
	copy(out, t.entries)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// Lookup resolves a raw model string (including provider prefixes like
// "anthropic/claude-sonnet-4-5-20250929", dots vs hyphens like "claude-opus-4.6",
// or dated snapshots like "gpt-5.2-2026-01-15") to its ModelPrice.
func (t *Table) Lookup(rawModel string) (ModelPrice, bool) {
	norm := normalizeModelKey(rawModel)
	if norm == "" {
		return ModelPrice{}, false
	}

	if p, ok := t.exact[norm]; ok {
		return p, true
	}

	// Prefix match against sorted canonical keys (longest first).
	for _, entry := range t.entries {
		key := normalizeModelKey(entry.Name)
		if strings.HasPrefix(norm, key) {
			// Guard boundary so "o3" does not match "o30" or "gpt-5" match "gpt-50".
			if len(norm) == len(key) {
				return entry, true
			}
			next := norm[len(key)]
			if next == '-' || next == '_' || next == '.' || next == '@' || next == ':' {
				return entry, true
			}
		}
	}

	return ModelPrice{}, false
}

// TokensCost calculates USD cost for n tokens at a per-million-token rate.
func TokensCost(tokens int64, perMTok float64) float64 {
	if tokens <= 0 || perMTok <= 0 {
		return 0
	}
	return (float64(tokens) / 1_000_000.0) * perMTok
}

func normalizeModelKey(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	// Strip provider prefixes (e.g. "anthropic/claude-sonnet-4-5", "openai/gpt-5.2-codex").
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	// Strip Bedrock / Vertex suffixes or prefixes like "us.anthropic." or ":0".
	if idx := strings.Index(s, ":"); idx > 0 {
		s = s[:idx]
	}
	if strings.HasPrefix(s, "anthropic.") {
		s = strings.TrimPrefix(s, "anthropic.")
	}
	// Normalize dotted Claude versions (e.g. claude-opus-4.6 -> claude-opus-4-6)
	// while keeping GPT dot versions intact (gpt-5.2, gpt-4.1).
	if strings.HasPrefix(s, "claude-") {
		s = strings.ReplaceAll(s, ".", "-")
	}
	return s
}

func inferProvider(model string) string {
	m := strings.ToLower(model)
	if strings.Contains(m, "claude") || strings.Contains(m, "anthropic") {
		return "anthropic"
	}
	if strings.Contains(m, "gpt") || strings.Contains(m, "codex") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.Contains(m, "openai") {
		return "openai"
	}
	return "unknown"
}
