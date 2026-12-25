package parser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// AgentKind identifies which coding agent produced a session log.
type AgentKind string

const (
	AgentClaude   AgentKind = "claude"
	AgentCodex    AgentKind = "codex"
	AgentOpenCode AgentKind = "opencode"
	AgentAll      AgentKind = "all"
)

// Turn is a privacy-safe normalized token-usage event from a single model call.
// Prompt text, file contents, tool arguments, and outputs are NEVER decoded or stored.
type Turn struct {
	SessionID             string    `json:"session_id"`
	Agent                 AgentKind `json:"agent"`
	Project               string    `json:"project"`
	Model                 string    `json:"model"`
	Timestamp             time.Time `json:"timestamp"`
	InputTokens           int64     `json:"input_tokens"`
	CacheCreationTokens   int64     `json:"cache_creation_tokens"`
	CacheCreation1hTokens int64     `json:"cache_creation_1h_tokens,omitempty"`
	CacheReadTokens       int64     `json:"cache_read_tokens"`
	OutputTokens          int64     `json:"output_tokens"`
	HasExplicitCompaction bool      `json:"has_explicit_compaction,omitempty"`
}

// TotalPromptTokens returns all input-side tokens (uncached + cache write + cache read).
func (t Turn) TotalPromptTokens() int64 {
	return t.InputTokens + t.CacheCreationTokens + t.CacheReadTokens
}

// Session groups chronologically ordered turns belonging to one coding session.
type Session struct {
	ID         string    `json:"id"`
	Agent      AgentKind `json:"agent"`
	Project    string    `json:"project"`
	SourceFile string    `json:"source_file,omitempty"`
	Turns      []Turn    `json:"turns"`
}

// ScanOptions controls log discovery and filtering.
type ScanOptions struct {
	Dir     string        // Custom directory to scan (overrides default agent paths).
	Agent   AgentKind     // Filter by agent: claude, codex, opencode, or all.
	Since   time.Duration // Include turns within [Now-Since, Now]; 0 means all history.
	Now     time.Time     // Reference time for --since filtering (defaults to time.Now()).
	Workers int           // Parallel file parsers (defaults to runtime.GOMAXPROCS(0)).
}

// ScanResult contains all discovered sessions and parser diagnostics.
type ScanResult struct {
	Sessions     []Session
	FilesScanned int
	LinesParsed  int
	LinesSkipped int
	Duration     time.Duration
}

type discoveredFile struct {
	path      string
	hintAgent AgentKind
}

// ParseAgentKind validates and normalizes an --agent flag value.
func ParseAgentKind(raw string) (AgentKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return AgentAll, nil
	case "claude", "claude-code", "claudecode":
		return AgentClaude, nil
	case "codex", "codex-cli":
		return AgentCodex, nil
	case "opencode", "open-code":
		return AgentOpenCode, nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected: claude, codex, opencode, all)", raw)
	}
}

// ParseSinceDuration parses human durations including day suffixes ("30d", "7d", "24h", "all").
func ParseSinceDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s == "all" || s == "0" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSuffix(s, "d")
		var days float64
		if _, err := fmt.Sscanf(numStr, "%f", &days); err != nil || days < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		return time.Duration(days * float64(24*time.Hour)), nil
	}
	if strings.HasSuffix(s, "w") {
		numStr := strings.TrimSuffix(s, "w")
		var weeks float64
		if _, err := fmt.Sscanf(numStr, "%f", &weeks); err != nil || weeks < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		return time.Duration(weeks * float64(7*24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q (examples: 30d, 7d, 24h, all)", raw)
	}
	return d, nil
}

// DefaultAgentDirs returns standard local session log locations for an agent.
func DefaultAgentDirs(home string, agent AgentKind) []discoveredFile {
	var roots []discoveredFile
	add := func(rel string, kind AgentKind) {
		p := filepath.Join(home, rel)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			roots = append(roots, discoveredFile{path: p, hintAgent: kind})
		}
	}
	if agent == AgentAll || agent == AgentClaude {
		add(filepath.Join(".claude", "projects"), AgentClaude)
	}
	if agent == AgentAll || agent == AgentCodex {
		add(filepath.Join(".codex", "sessions"), AgentCodex)
	}
	if agent == AgentAll || agent == AgentOpenCode {
		add(filepath.Join(".local", "share", "opencode", "storage"), AgentOpenCode)
		add(filepath.Join(".opencode", "sessions"), AgentOpenCode)
	}
	return roots
}

// DiscoverAndParse discovers and parses local coding-agent session logs.
func DiscoverAndParse(opts ScanOptions) (*ScanResult, error) {
	start := time.Now()
	if opts.Agent == "" {
		opts.Agent = AgentAll
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if opts.Workers <= 0 {
		opts.Workers = runtime.GOMAXPROCS(0)
		if opts.Workers < 1 {
			opts.Workers = 1
		}
	}

	var roots []discoveredFile
	if opts.Dir != "" {
		info, err := os.Stat(opts.Dir)
		if err != nil {
			return nil, fmt.Errorf("scan dir %q: %w", opts.Dir, err)
		}
		if !info.IsDir() {
			roots = append(roots, discoveredFile{path: opts.Dir, hintAgent: opts.Agent})
		} else {
			roots = append(roots, discoveredFile{path: opts.Dir, hintAgent: opts.Agent})
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home directory: %w", err)
		}
		roots = DefaultAgentDirs(home, opts.Agent)
	}

	var files []discoveredFile
	for _, root := range roots {
		info, err := os.Stat(root.path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if isSupportedLogExt(root.path) {
				files = append(files, root)
			}
			continue
		}
		_ = filepath.WalkDir(root.path, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if isSupportedLogExt(path) {
				files = append(files, discoveredFile{path: path, hintAgent: root.hintAgent})
			}
			return nil
		})
	}

	var cutoff time.Time
	if opts.Since > 0 {
		cutoff = opts.Now.Add(-opts.Since)
	}

	return parseFilesParallel(files, opts.Agent, cutoff, opts.Workers, start)
}

// ParseFS parses all synthetic or embedded log files from an fs.FS (used by demo and tests).
func ParseFS(fsys fs.FS, agentFilter AgentKind, since time.Duration, now time.Time) (*ScanResult, error) {
	start := time.Now()
	if agentFilter == "" {
		agentFilter = AgentAll
	}
	if now.IsZero() {
		now = time.Now()
	}
	var cutoff time.Time
	if since > 0 {
		cutoff = now.Add(-since)
	}

	var paths []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && isSupportedLogExt(path) {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	res := &ScanResult{}
	sessionsByKey := make(map[string]*Session)

	for _, p := range paths {
		f, err := fsys.Open(p)
		if err != nil {
			continue
		}
		res.FilesScanned++
		hint := inferHintFromPath(p, agentFilter)
		turns, parsed, skipped := parseReader(f, p, hint)
		_ = f.Close()
		res.LinesParsed += parsed
		res.LinesSkipped += skipped
		mergeTurns(sessionsByKey, turns, p, agentFilter, cutoff)
	}

	res.Sessions = finalizeSessions(sessionsByKey)
	res.Duration = time.Since(start)
	return res, nil
}

func parseFilesParallel(files []discoveredFile, agentFilter AgentKind, cutoff time.Time, workers int, start time.Time) (*ScanResult, error) {
	res := &ScanResult{FilesScanned: len(files)}
	if len(files) == 0 {
		res.Duration = time.Since(start)
		return res, nil
	}

	if workers > len(files) {
		workers = len(files)
	}

	type fileOutput struct {
		path    string
		turns   []Turn
		parsed  int
		skipped int
	}

	jobs := make(chan discoveredFile, len(files))
	results := make(chan fileOutput, len(files))

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				f, err := os.Open(job.path)
				if err != nil {
					results <- fileOutput{path: job.path}
					continue
				}
				hint := job.hintAgent
				if hint == "" || hint == AgentAll {
					hint = inferHintFromPath(job.path, AgentAll)
				}
				turns, parsed, skipped := parseReader(f, job.path, hint)
				_ = f.Close()
				results <- fileOutput{
					path:    job.path,
					turns:   turns,
					parsed:  parsed,
					skipped: skipped,
				}
			}
		}()
	}

	for _, file := range files {
		jobs <- file
	}
	close(jobs)

	go func() {
		wg.Wait()
		close(results)
	}()

	sessionsByKey := make(map[string]*Session)
	for out := range results {
		res.LinesParsed += out.parsed
		res.LinesSkipped += out.skipped
		mergeTurns(sessionsByKey, out.turns, out.path, agentFilter, cutoff)
	}

	res.Sessions = finalizeSessions(sessionsByKey)
	res.Duration = time.Since(start)
	return res, nil
}

func mergeTurns(byKey map[string]*Session, turns []Turn, sourcePath string, filter AgentKind, cutoff time.Time) {
	for _, t := range turns {
		if filter != "" && filter != AgentAll && t.Agent != filter {
			continue
		}
		if !cutoff.IsZero() && !t.Timestamp.IsZero() && t.Timestamp.Before(cutoff) {
			continue
		}
		key := string(t.Agent) + "|" + t.SessionID
		sess, ok := byKey[key]
		if !ok {
			sess = &Session{
				ID:         t.SessionID,
				Agent:      t.Agent,
				Project:    t.Project,
				SourceFile: sourcePath,
			}
			byKey[key] = sess
		}
		if sess.Project == "" && t.Project != "" {
			sess.Project = t.Project
		}
		sess.Turns = append(sess.Turns, t)
	}
}

func finalizeSessions(byKey map[string]*Session) []Session {
	sessions := make([]Session, 0, len(byKey))
	for _, s := range byKey {
		if len(s.Turns) == 0 {
			continue
		}
		sort.SliceStable(s.Turns, func(i, j int) bool {
			return s.Turns[i].Timestamp.Before(s.Turns[j].Timestamp)
		})
		sessions = append(sessions, *s)
	}
	sort.Slice(sessions, func(i, j int) bool {
		ti, tj := sessions[i].Turns[0].Timestamp, sessions[j].Turns[0].Timestamp
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if sessions[i].Agent != sessions[j].Agent {
			return sessions[i].Agent < sessions[j].Agent
		}
		return sessions[i].ID < sessions[j].ID
	})
	return sessions
}

func isSupportedLogExt(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".jsonl" || ext == ".json"
}

func inferHintFromPath(path string, fallback AgentKind) AgentKind {
	lower := strings.ToLower(filepath.ToSlash(path))
	switch {
	case strings.Contains(lower, ".claude") || strings.Contains(lower, "/claude"):
		return AgentClaude
	case strings.Contains(lower, ".codex") || strings.Contains(lower, "/codex") || strings.Contains(lower, "rollout-"):
		return AgentCodex
	case strings.Contains(lower, "opencode"):
		return AgentOpenCode
	default:
		return fallback
	}
}

// Minimal privacy-safe structs for decoding ONLY metadata & numeric token usage.

type claudeRecord struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"sessionId"`
	Timestamp string `json:"timestamp"`
	CWD       string `json:"cwd"`
	Message   *struct {
		ID    string `json:"id"`
		Role  string `json:"role"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreation            *struct {
				Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
				Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

type codexUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
	InputTokensDetails    *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u codexUsage) cached() int64 {
	if u.CachedInputTokens > 0 {
		return u.CachedInputTokens
	}
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens > 0 {
		return u.InputTokensDetails.CachedTokens
	}
	return 0
}

type codexRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexSessionMeta struct {
	ID    string `json:"id"`
	CWD   string `json:"cwd"`
	Model string `json:"model"`
}

type codexTurnContext struct {
	Model string `json:"model"`
	CWD   string `json:"cwd"`
}

type codexEventPayload struct {
	Type string `json:"type"`
	Info *struct {
		Model           string      `json:"model"`
		LastTokenUsage  *codexUsage `json:"last_token_usage"`
		TotalTokenUsage *codexUsage `json:"total_token_usage"`
	} `json:"info"`
}

type openCodeTokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     *struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

type openCodeRecord struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionID"`
	SessionId string          `json:"session_id"`
	ModelID   string          `json:"modelID"`
	Model     string          `json:"model"`
	Project   string          `json:"project"`
	Directory string          `json:"directory"`
	Timestamp json.RawMessage `json:"timestamp"`
	Time      *struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Tokens *openCodeTokens `json:"tokens"`
	Part   *struct {
		Type   string          `json:"type"`
		Model  string          `json:"model"`
		Tokens *openCodeTokens `json:"tokens"`
	} `json:"part"`
}

func parseReader(r io.Reader, sourcePath string, hint AgentKind) ([]Turn, int, int) {
	if strings.EqualFold(filepath.Ext(sourcePath), ".json") {
		raw, err := io.ReadAll(io.LimitReader(r, 8*1024*1024))
		if err != nil {
			return nil, 0, 1
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil, 0, 0
		}
		// Single JSON object (OpenCode storage/message or storage/part file)
		if trimmed[0] == '{' {
			if turn, ok := parseOpenCodeObject(trimmed, sourcePath); ok {
				return []Turn{turn}, 1, 0
			}
			return nil, 0, 0
		}
		return nil, 0, 0
	}

	br := bufio.NewReaderSize(r, 64*1024)
	defaultSessionID := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	defaultProject := deriveProjectFromPath(sourcePath)

	// Per-file state for deduplication and context tracking.
	claudeByMsgID := make(map[string]int) // message.id -> index in turns
	var turns []Turn
	pendingCompaction := false

	codexSessionID := defaultSessionID
	codexProject := defaultProject
	codexModel := "gpt-5.2-codex"
	var prevCodexTotal *codexUsage

	parsed := 0
	skipped := 0

	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				parsed++
				ok := false

				// Fast-path agent dispatch based on cheap substring checks before JSON unmarshaling.
				isCodexLine := hint == AgentCodex ||
					bytes.Contains(trimmed, []byte(`"token_count"`)) ||
					bytes.Contains(trimmed, []byte(`"session_meta"`)) ||
					bytes.Contains(trimmed, []byte(`"turn_context"`)) ||
					bytes.Contains(trimmed, []byte(`"last_token_usage"`))

				isOpenCodeLine := hint == AgentOpenCode ||
					bytes.Contains(trimmed, []byte(`"step_finish"`)) ||
					bytes.Contains(trimmed, []byte(`"step-finish"`)) ||
					(bytes.Contains(trimmed, []byte(`"tokens"`)) && bytes.Contains(trimmed, []byte(`"cache"`)) && !bytes.Contains(trimmed, []byte(`"cache_read_input_tokens"`)))

				if isCodexLine {
					var rec codexRecord
					if jErr := json.Unmarshal(trimmed, &rec); jErr == nil {
						ok = true
						switch rec.Type {
						case "session_meta":
							var meta codexSessionMeta
							if json.Unmarshal(rec.Payload, &meta) == nil {
								if meta.ID != "" {
									codexSessionID = meta.ID
								}
								if meta.CWD != "" {
									codexProject = safeProjectBase(meta.CWD)
								}
								if meta.Model != "" {
									codexModel = meta.Model
								}
							}
						case "turn_context":
							var tc codexTurnContext
							if json.Unmarshal(rec.Payload, &tc) == nil {
								if tc.Model != "" {
									codexModel = tc.Model
								}
								if tc.CWD != "" {
									codexProject = safeProjectBase(tc.CWD)
								}
							}
						case "compacted":
							pendingCompaction = true
						case "event_msg":
							var ev codexEventPayload
							if json.Unmarshal(rec.Payload, &ev) == nil {
								if ev.Type == "context_compacted" || ev.Type == "compacted" {
									pendingCompaction = true
								} else if ev.Type == "token_count" && ev.Info != nil {
									if ev.Info.Model != "" {
										codexModel = ev.Info.Model
									}
									u, dup := extractCodexDelta(ev.Info.LastTokenUsage, ev.Info.TotalTokenUsage, &prevCodexTotal)
									if !dup && u != nil && u.InputTokens > 0 {
										cached := u.cached()
										if cached > u.InputTokens {
											cached = u.InputTokens
										}
										uncached := u.InputTokens - cached
										ts := parseTimestampString(rec.Timestamp)
										turns = append(turns, Turn{
											SessionID:             codexSessionID,
											Agent:                 AgentCodex,
											Project:               codexProject,
											Model:                 codexModel,
											Timestamp:             ts,
											InputTokens:           uncached,
											CacheReadTokens:       cached,
											OutputTokens:          u.OutputTokens,
											HasExplicitCompaction: pendingCompaction,
										})
										pendingCompaction = false
									}
								}
							}
						}
					} else {
						skipped++
					}
				} else if isOpenCodeLine {
					if turn, matched := parseOpenCodeObject(trimmed, sourcePath); matched {
						ok = true
						if turn.SessionID == "" {
							turn.SessionID = defaultSessionID
						}
						if turn.Project == "" {
							turn.Project = defaultProject
						}
						turns = append(turns, turn)
					}
				}

				if !ok && !isCodexLine {
					// Claude Code JSONL record (default path).
					if bytes.Contains(trimmed, []byte(`"compact_boundary"`)) || bytes.Contains(trimmed, []byte(`"microcompact_boundary"`)) {
						pendingCompaction = true
						ok = true
					} else if bytes.Contains(trimmed, []byte(`"usage"`)) {
						var rec claudeRecord
						if jErr := json.Unmarshal(trimmed, &rec); jErr == nil {
							ok = true
							if rec.Message != nil && rec.Message.Usage != nil && (rec.Type == "assistant" || rec.Message.Role == "assistant" || rec.Type == "") {
								u := rec.Message.Usage
								cacheWrite := u.CacheCreationInputTokens
								var cacheWrite1h int64
								if u.CacheCreation != nil {
									cacheWrite1h = u.CacheCreation.Ephemeral1hInputTokens
									if cacheWrite == 0 {
										cacheWrite = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
									}
								}
								totalPrompt := u.InputTokens + cacheWrite + u.CacheReadInputTokens
								if totalPrompt > 0 {
									sessID := rec.SessionID
									if sessID == "" {
										sessID = defaultSessionID
									}
									proj := defaultProject
									if rec.CWD != "" {
										proj = safeProjectBase(rec.CWD)
									}
									turn := Turn{
										SessionID:             sessID,
										Agent:                 AgentClaude,
										Project:               proj,
										Model:                 rec.Message.Model,
										Timestamp:             parseTimestampString(rec.Timestamp),
										InputTokens:           u.InputTokens,
										CacheCreationTokens:   cacheWrite,
										CacheCreation1hTokens: cacheWrite1h,
										CacheReadTokens:       u.CacheReadInputTokens,
										OutputTokens:          u.OutputTokens,
										HasExplicitCompaction: pendingCompaction,
									}
									pendingCompaction = false

									// Deduplicate streaming assistant chunks sharing message.id.
									if rec.Message.ID != "" {
										if idx, exists := claudeByMsgID[rec.Message.ID]; exists {
											// Preserve compaction flag and keep the higher/final token usage.
											hadCompact := turns[idx].HasExplicitCompaction
											if turn.TotalPromptTokens() >= turns[idx].TotalPromptTokens() && turn.OutputTokens >= turns[idx].OutputTokens {
												turn.HasExplicitCompaction = hadCompact || turn.HasExplicitCompaction
												turns[idx] = turn
											}
										} else {
											claudeByMsgID[rec.Message.ID] = len(turns)
											turns = append(turns, turn)
										}
									} else {
										turns = append(turns, turn)
									}
								}
							}
						} else {
							skipped++
						}
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				skipped++
			}
			break
		}
	}

	return turns, parsed, skipped
}

func extractCodexDelta(last, total *codexUsage, prevTotal **codexUsage) (*codexUsage, bool) {
	if total != nil {
		if *prevTotal != nil &&
			total.InputTokens == (*prevTotal).InputTokens &&
			total.cached() == (*prevTotal).cached() &&
			total.OutputTokens == (*prevTotal).OutputTokens {
			// Duplicate telemetry tick for the same turn.
			return nil, true
		}
		if last != nil && last.InputTokens > 0 {
			cp := *total
			*prevTotal = &cp
			return last, false
		}
		if *prevTotal != nil {
			delta := &codexUsage{
				InputTokens:       total.InputTokens - (*prevTotal).InputTokens,
				CachedInputTokens: total.cached() - (*prevTotal).cached(),
				OutputTokens:      total.OutputTokens - (*prevTotal).OutputTokens,
			}
			cp := *total
			*prevTotal = &cp
			if delta.InputTokens <= 0 {
				return nil, true
			}
			if delta.CachedInputTokens < 0 {
				delta.CachedInputTokens = 0
			}
			return delta, false
		}
		cp := *total
		*prevTotal = &cp
		return total, false
	}
	if last != nil && last.InputTokens > 0 {
		return last, false
	}
	return nil, true
}

func parseOpenCodeObject(raw []byte, sourcePath string) (Turn, bool) {
	var rec openCodeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Turn{}, false
	}
	var tok *openCodeTokens
	model := rec.ModelID
	if model == "" {
		model = rec.Model
	}
	if rec.Part != nil && rec.Part.Tokens != nil {
		tok = rec.Part.Tokens
		if model == "" {
			model = rec.Part.Model
		}
	} else if rec.Tokens != nil {
		tok = rec.Tokens
	}
	if tok == nil {
		return Turn{}, false
	}
	var cacheRead, cacheWrite int64
	if tok.Cache != nil {
		cacheRead = tok.Cache.Read
		cacheWrite = tok.Cache.Write
	}
	if tok.Input+cacheRead+cacheWrite <= 0 {
		return Turn{}, false
	}

	sessID := rec.SessionID
	if sessID == "" {
		sessID = rec.SessionId
	}
	if sessID == "" {
		sessID = strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	}
	proj := rec.Project
	if proj == "" && rec.Directory != "" {
		proj = safeProjectBase(rec.Directory)
	}
	if proj == "" {
		proj = deriveProjectFromPath(sourcePath)
	}
	if model == "" {
		model = "claude-sonnet-4-5"
	}

	ts := parseOpenCodeTimestamp(rec)

	return Turn{
		SessionID:           sessID,
		Agent:               AgentOpenCode,
		Project:             proj,
		Model:               model,
		Timestamp:           ts,
		InputTokens:         tok.Input,
		CacheCreationTokens: cacheWrite,
		CacheReadTokens:     cacheRead,
		OutputTokens:        tok.Output + tok.Reasoning,
	}, true
}

func parseOpenCodeTimestamp(rec openCodeRecord) time.Time {
	if len(rec.Timestamp) > 0 {
		var ms int64
		if err := json.Unmarshal(rec.Timestamp, &ms); err == nil && ms > 0 {
			if ms > 1e12 {
				return time.UnixMilli(ms).UTC()
			}
			return time.Unix(ms, 0).UTC()
		}
		var s string
		if err := json.Unmarshal(rec.Timestamp, &s); err == nil {
			if t := parseTimestampString(s); !t.IsZero() {
				return t
			}
		}
	}
	if rec.Time != nil {
		ms := rec.Time.Completed
		if ms == 0 {
			ms = rec.Time.Created
		}
		if ms > 0 {
			if ms > 1e12 {
				return time.UnixMilli(ms).UTC()
			}
			return time.Unix(ms, 0).UTC()
		}
	}
	return time.Time{}
}

func parseTimestampString(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func safeProjectBase(cwd string) string {
	clean := filepath.Clean(strings.TrimSpace(cwd))
	if clean == "" || clean == "." || clean == "/" {
		return "unknown-project"
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == "/" {
		return "unknown-project"
	}
	return base
}

func deriveProjectFromPath(path string) string {
	dir := filepath.Base(filepath.Dir(path))
	if dir == "" || dir == "." || dir == "/" || dir == "sessions" || dir == "projects" || dir == "fixtures" {
		return "unknown-project"
	}
	// Claude Code encodes project directories like "-Users-dev-billing-api".
	// Keep only the trailing segment if it looks like an encoded absolute path.
	if strings.HasPrefix(dir, "-") {
		parts := strings.Split(strings.TrimPrefix(dir, "-"), "-")
		if len(parts) >= 2 {
			// Rejoin the last 2 short tokens if hyphenated repo name like "billing-api"
			// when parent looks like home/workspace path; otherwise return dir safely trimmed.
			return strings.TrimPrefix(dir, "-")
		}
	}
	return dir
}
