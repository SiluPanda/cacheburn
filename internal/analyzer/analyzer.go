package analyzer

import (
	"fmt"
	"sort"
	"time"

	"github.com/SiluPanda/cacheburn/internal/parser"
	"github.com/SiluPanda/cacheburn/internal/pricing"
)

// RootCause categorizes why an avoidable prompt-cache miss occurred.
type RootCause string

const (
	CauseTTLIdleCliff         RootCause = "TTL_IDLE_CLIFF"
	CauseMidSessionPrefixBust RootCause = "MID_SESSION_PREFIX_BUST"
	CauseCompactionReload     RootCause = "COMPACTION_RELOAD"
	CauseUncachedLargeTurn    RootCause = "UNCACHED_LARGE_TURN"
)

// Config tunes root-cause detection thresholds.
type Config struct {
	TTLSeconds          int     // Idle threshold in seconds (default 300s = 5m).
	PrefixDropThreshold float64 // Fractional drop in cache_read triggers bust (default 0.30).
	CompactionDropRatio float64 // Fractional drop in total prompt size triggers compaction (default 0.40).
	LargeTurnTokens     int64   // Prompt token threshold for UNCACHED_LARGE_TURN (default 4000).
	MinReloadTokens     int64   // Minimum reloaded tokens to classify as an event (default 1000).
	ShareMode           bool    // Strip file paths and anonymize project/session names.
}

// DefaultConfig returns sensible defaults aligned with Anthropic/OpenAI caching.
func DefaultConfig() Config {
	return Config{
		TTLSeconds:          300,
		PrefixDropThreshold: 0.30,
		CompactionDropRatio: 0.40,
		LargeTurnTokens:     4000,
		MinReloadTokens:     1000,
	}
}

// CauseSummary aggregates counts, reloaded tokens, and avoidable USD waste for one root cause.
type CauseSummary struct {
	Cause          RootCause `json:"cause"`
	Events         int       `json:"events"`
	ReloadedTokens int64     `json:"reloaded_tokens"`
	WasteUSD       float64   `json:"waste_usd"`
	ShareOfWaste   float64   `json:"share_of_waste_pct"`
	Recommendation string    `json:"recommendation"`
}

// AgentSummary aggregates metrics per coding agent.
type AgentSummary struct {
	Agent          parser.AgentKind `json:"agent"`
	Sessions       int              `json:"sessions"`
	Turns          int              `json:"turns"`
	PromptTokens   int64            `json:"prompt_tokens"`
	CacheReadToks  int64            `json:"cache_read_tokens"`
	CacheWriteToks int64            `json:"cache_write_tokens"`
	UncachedToks   int64            `json:"uncached_input_tokens"`
	CacheHitRate   float64          `json:"cache_hit_rate_pct"`
	InputSpendUSD  float64          `json:"input_spend_usd"`
	WasteUSD       float64          `json:"waste_usd"`
}

// ModelSummary aggregates metrics per LLM model.
type ModelSummary struct {
	Model          string  `json:"model"`
	Turns          int     `json:"turns"`
	PromptTokens   int64   `json:"prompt_tokens"`
	CacheReadToks  int64   `json:"cache_read_tokens"`
	CacheWriteToks int64   `json:"cache_write_tokens"`
	UncachedToks   int64   `json:"uncached_input_tokens"`
	CacheHitRate   float64 `json:"cache_hit_rate_pct"`
	InputSpendUSD  float64 `json:"input_spend_usd"`
	WasteUSD       float64 `json:"waste_usd"`
	Priced         bool    `json:"priced"`
}

// SessionHotspot highlights one high-waste session.
type SessionHotspot struct {
	SessionID    string           `json:"session_id"`
	Agent        parser.AgentKind `json:"agent"`
	Project      string           `json:"project"`
	Turns        int              `json:"turns"`
	CacheHitRate float64          `json:"cache_hit_rate_pct"`
	TopCause     RootCause        `json:"top_cause"`
	MissEvents   int              `json:"miss_events"`
	WasteUSD     float64          `json:"waste_usd"`
}

// MissEvent records an individual avoidable cache-miss attribution.
type MissEvent struct {
	SessionID      string           `json:"session_id"`
	Agent          parser.AgentKind `json:"agent"`
	Model          string           `json:"model"`
	TurnIndex      int              `json:"turn_index"`
	Timestamp      time.Time        `json:"timestamp"`
	GapSeconds     float64          `json:"gap_seconds"`
	Cause          RootCause        `json:"cause"`
	ReloadedTokens int64            `json:"reloaded_tokens"`
	WasteUSD       float64          `json:"waste_usd"`
}

// Report is the complete cache-miss cost analysis result.
type Report struct {
	Redacted           bool             `json:"redacted"`
	TTLSeconds         int              `json:"ttl_seconds"`
	FilesScanned       int              `json:"files_scanned"`
	SessionsAnalyzed   int              `json:"sessions_analyzed"`
	TurnsAnalyzed      int              `json:"turns_analyzed"`
	EarliestTurn       time.Time        `json:"earliest_turn,omitempty"`
	LatestTurn         time.Time        `json:"latest_turn,omitempty"`
	ScanDurationMs     float64          `json:"scan_duration_ms"`
	TotalPromptTokens  int64            `json:"total_prompt_tokens"`
	CacheReadTokens    int64            `json:"cache_read_tokens"`
	CacheWriteTokens   int64            `json:"cache_write_tokens"`
	UncachedTokens     int64            `json:"uncached_input_tokens"`
	OutputTokens       int64            `json:"output_tokens"`
	CacheHitRate       float64          `json:"cache_hit_rate_pct"`
	CacheReadCostUSD   float64          `json:"cache_read_cost_usd"`
	CacheWriteCostUSD  float64          `json:"cache_write_cost_usd"`
	UncachedCostUSD    float64          `json:"uncached_input_cost_usd"`
	TotalInputCostUSD  float64          `json:"total_input_cost_usd"`
	OutputCostUSD      float64          `json:"output_cost_usd"`
	AvoidableWasteUSD  float64          `json:"avoidable_waste_usd"`
	WasteShareOfInput  float64          `json:"waste_share_of_input_pct"`
	TotalMissEvents    int              `json:"total_miss_events"`
	Causes             []CauseSummary   `json:"causes"`
	Agents             []AgentSummary   `json:"agents"`
	Models             []ModelSummary   `json:"models"`
	TopSessions        []SessionHotspot `json:"top_sessions"`
	UnknownModels      []string         `json:"unknown_models,omitempty"`
	Events             []MissEvent      `json:"-"`
}

// RecommendationFor returns the actionable fix recommendation for a root cause.
func RecommendationFor(cause RootCause) string {
	switch cause {
	case CauseTTLIdleCliff:
		return "Batch follow-up prompts within the 5-minute TTL window, enable 1-hour extended cache TTL for long pauses, or start a fresh session after breaks instead of reloading large contexts."
	case CauseMidSessionPrefixBust:
		return "Run 'cacheburn trace' against your agent endpoint to pinpoint the exact JSON path mutating mid-session (common culprits: dynamic system timestamps, MCP tool-list reordering, or mid-session CLAUDE.md edits)."
	case CauseCompactionReload:
		return "Avoid repeated mid-session compaction; start a clean session per task boundary or raise your auto-compact threshold so warm prefixes are not repeatedly rewritten."
	case CauseUncachedLargeTurn:
		return "Verify prompt caching is enabled for this provider/model and that static system + tool prefixes exceed the model's minimum cacheable token threshold (1,024-4,096 tokens)."
	default:
		return "Inspect request prefix stability with 'cacheburn trace'."
	}
}

// Analyze computes exact cache read/write/uncached spend and avoidable waste
// ranked by root cause across all parsed sessions.
func Analyze(scan *parser.ScanResult, table *pricing.Table, cfg Config) *Report {
	if table == nil {
		table = pricing.DefaultTable()
	}
	if cfg.TTLSeconds <= 0 {
		cfg.TTLSeconds = 300
	}
	if cfg.PrefixDropThreshold <= 0 {
		cfg.PrefixDropThreshold = 0.30
	}
	if cfg.CompactionDropRatio <= 0 {
		cfg.CompactionDropRatio = 0.40
	}
	if cfg.LargeTurnTokens <= 0 {
		cfg.LargeTurnTokens = 4000
	}
	if cfg.MinReloadTokens <= 0 {
		cfg.MinReloadTokens = 1000
	}

	rep := &Report{
		Redacted:         cfg.ShareMode,
		TTLSeconds:       cfg.TTLSeconds,
		FilesScanned:     scan.FilesScanned,
		SessionsAnalyzed: len(scan.Sessions),
		ScanDurationMs:   float64(scan.Duration.Microseconds()) / 1000.0,
	}

	causeMap := map[RootCause]*CauseSummary{
		CauseTTLIdleCliff:         {Cause: CauseTTLIdleCliff, Recommendation: RecommendationFor(CauseTTLIdleCliff)},
		CauseMidSessionPrefixBust: {Cause: CauseMidSessionPrefixBust, Recommendation: RecommendationFor(CauseMidSessionPrefixBust)},
		CauseCompactionReload:     {Cause: CauseCompactionReload, Recommendation: RecommendationFor(CauseCompactionReload)},
		CauseUncachedLargeTurn:    {Cause: CauseUncachedLargeTurn, Recommendation: RecommendationFor(CauseUncachedLargeTurn)},
	}

	agentMap := make(map[parser.AgentKind]*AgentSummary)
	modelMap := make(map[string]*ModelSummary)
	unknownSet := make(map[string]struct{})
	projectAnon := make(map[string]string)

	var hotspots []SessionHotspot
	ttlDur := time.Duration(cfg.TTLSeconds) * time.Second

	for sIdx, sess := range scan.Sessions {
		if len(sess.Turns) == 0 {
			continue
		}

		agentAgg := agentMap[sess.Agent]
		if agentAgg == nil {
			agentAgg = &AgentSummary{Agent: sess.Agent}
			agentMap[sess.Agent] = agentAgg
		}
		agentAgg.Sessions++

		displaySessionID := sess.ID
		displayProject := sess.Project
		if cfg.ShareMode {
			displaySessionID = fmt.Sprintf("sess-%02d", sIdx+1)
			anon, ok := projectAnon[sess.Project]
			if !ok {
				anon = fmt.Sprintf("project-%02d", len(projectAnon)+1)
				projectAnon[sess.Project] = anon
			}
			displayProject = anon
		}

		var sessPrompt, sessCacheRead int64
		var sessWaste float64
		var sessMisses int
		sessCauseWaste := make(map[RootCause]float64)

		for i, curr := range sess.Turns {
			rep.TurnsAnalyzed++
			agentAgg.Turns++

			if !curr.Timestamp.IsZero() {
				if rep.EarliestTurn.IsZero() || curr.Timestamp.Before(rep.EarliestTurn) {
					rep.EarliestTurn = curr.Timestamp
				}
				if rep.LatestTurn.IsZero() || curr.Timestamp.After(rep.LatestTurn) {
					rep.LatestTurn = curr.Timestamp
				}
			}

			currPrompt := curr.TotalPromptTokens()
			rep.TotalPromptTokens += currPrompt
			rep.CacheReadTokens += curr.CacheReadTokens
			rep.CacheWriteTokens += curr.CacheCreationTokens
			rep.UncachedTokens += curr.InputTokens
			rep.OutputTokens += curr.OutputTokens

			agentAgg.PromptTokens += currPrompt
			agentAgg.CacheReadToks += curr.CacheReadTokens
			agentAgg.CacheWriteToks += curr.CacheCreationTokens
			agentAgg.UncachedToks += curr.InputTokens

			sessPrompt += currPrompt
			sessCacheRead += curr.CacheReadTokens

			price, priced := table.Lookup(curr.Model)
			modelKey := curr.Model
			if modelKey == "" {
				modelKey = "unknown"
			}
			mAgg := modelMap[modelKey]
			if mAgg == nil {
				mAgg = &ModelSummary{Model: modelKey, Priced: priced}
				modelMap[modelKey] = mAgg
			}
			mAgg.Turns++
			mAgg.PromptTokens += currPrompt
			mAgg.CacheReadToks += curr.CacheReadTokens
			mAgg.CacheWriteToks += curr.CacheCreationTokens
			mAgg.UncachedToks += curr.InputTokens

			var turnInputCost float64
			if priced {
				readCost := pricing.TokensCost(curr.CacheReadTokens, price.CacheReadPerMTok)
				write5m := curr.CacheCreationTokens - curr.CacheCreation1hTokens
				if write5m < 0 {
					write5m = 0
				}
				writeCost := pricing.TokensCost(write5m, price.CacheWrite5mPerMTok) +
					pricing.TokensCost(curr.CacheCreation1hTokens, price.CacheWrite1hPerMTok)
				uncachedCost := pricing.TokensCost(curr.InputTokens, price.InputPerMTok)
				outCost := pricing.TokensCost(curr.OutputTokens, price.OutputPerMTok)

				turnInputCost = readCost + writeCost + uncachedCost

				rep.CacheReadCostUSD += readCost
				rep.CacheWriteCostUSD += writeCost
				rep.UncachedCostUSD += uncachedCost
				rep.TotalInputCostUSD += turnInputCost
				rep.OutputCostUSD += outCost

				agentAgg.InputSpendUSD += turnInputCost
				mAgg.InputSpendUSD += turnInputCost
			} else {
				unknownSet[modelKey] = struct{}{}
			}

			// Root-cause classification for avoidable cache misses.
			cause, reloaded, wasteUSD, gapSec := classifyTurn(sess.Turns, i, price, priced, ttlDur, cfg)
			if cause != "" && reloaded > 0 {
				rep.TotalMissEvents++
				rep.AvoidableWasteUSD += wasteUSD
				agentAgg.WasteUSD += wasteUSD
				mAgg.WasteUSD += wasteUSD

				cs := causeMap[cause]
				cs.Events++
				cs.ReloadedTokens += reloaded
				cs.WasteUSD += wasteUSD

				sessWaste += wasteUSD
				sessMisses++
				sessCauseWaste[cause] += wasteUSD

				rep.Events = append(rep.Events, MissEvent{
					SessionID:      displaySessionID,
					Agent:          sess.Agent,
					Model:          modelKey,
					TurnIndex:      i,
					Timestamp:      curr.Timestamp,
					GapSeconds:     gapSec,
					Cause:          cause,
					ReloadedTokens: reloaded,
					WasteUSD:       wasteUSD,
				})
			}
		}

		if sessWaste > 0 || sessMisses > 0 {
			var topCause RootCause
			var topVal float64
			for c, v := range sessCauseWaste {
				if v > topVal || (v == topVal && string(c) < string(topCause)) {
					topCause = c
					topVal = v
				}
			}
			hotspots = append(hotspots, SessionHotspot{
				SessionID:    displaySessionID,
				Agent:        sess.Agent,
				Project:      displayProject,
				Turns:        len(sess.Turns),
				CacheHitRate: pct(sessCacheRead, sessPrompt),
				TopCause:     topCause,
				MissEvents:   sessMisses,
				WasteUSD:     sessWaste,
			})
		}
	}

	rep.CacheHitRate = pct(rep.CacheReadTokens, rep.TotalPromptTokens)
	if rep.TotalInputCostUSD > 0 {
		rep.WasteShareOfInput = (rep.AvoidableWasteUSD / rep.TotalInputCostUSD) * 100.0
	}

	// Build ranked causes list (highest dollar burn first).
	for _, cs := range causeMap {
		if rep.AvoidableWasteUSD > 0 {
			cs.ShareOfWaste = (cs.WasteUSD / rep.AvoidableWasteUSD) * 100.0
		}
		rep.Causes = append(rep.Causes, *cs)
	}
	sort.Slice(rep.Causes, func(i, j int) bool {
		if rep.Causes[i].WasteUSD != rep.Causes[j].WasteUSD {
			return rep.Causes[i].WasteUSD > rep.Causes[j].WasteUSD
		}
		if rep.Causes[i].Events != rep.Causes[j].Events {
			return rep.Causes[i].Events > rep.Causes[j].Events
		}
		return rep.Causes[i].Cause < rep.Causes[j].Cause
	})

	for _, a := range agentMap {
		a.CacheHitRate = pct(a.CacheReadToks, a.PromptTokens)
		rep.Agents = append(rep.Agents, *a)
	}
	sort.Slice(rep.Agents, func(i, j int) bool {
		if rep.Agents[i].WasteUSD != rep.Agents[j].WasteUSD {
			return rep.Agents[i].WasteUSD > rep.Agents[j].WasteUSD
		}
		return rep.Agents[i].Agent < rep.Agents[j].Agent
	})

	for _, m := range modelMap {
		m.CacheHitRate = pct(m.CacheReadToks, m.PromptTokens)
		rep.Models = append(rep.Models, *m)
	}
	sort.Slice(rep.Models, func(i, j int) bool {
		if rep.Models[i].InputSpendUSD != rep.Models[j].InputSpendUSD {
			return rep.Models[i].InputSpendUSD > rep.Models[j].InputSpendUSD
		}
		return rep.Models[i].Model < rep.Models[j].Model
	})

	sort.Slice(hotspots, func(i, j int) bool {
		if hotspots[i].WasteUSD != hotspots[j].WasteUSD {
			return hotspots[i].WasteUSD > hotspots[j].WasteUSD
		}
		return hotspots[i].SessionID < hotspots[j].SessionID
	})
	if len(hotspots) > 5 {
		hotspots = hotspots[:5]
	}
	rep.TopSessions = hotspots

	for u := range unknownSet {
		rep.UnknownModels = append(rep.UnknownModels, u)
	}
	sort.Strings(rep.UnknownModels)

	return rep
}

func classifyTurn(turns []parser.Turn, i int, price pricing.ModelPrice, priced bool, ttl time.Duration, cfg Config) (RootCause, int64, float64, float64) {
	curr := turns[i]
	currPrompt := curr.TotalPromptTokens()
	isImplicitCacheProvider := price.Provider == "openai" || curr.Agent == parser.AgentCodex

	// Turn 0: only flag UNCACHED_LARGE_TURN for explicit-cache providers where
	// neither cache_read nor cache_creation fired on a >4k prompt.
	if i == 0 {
		if !isImplicitCacheProvider && curr.CacheReadTokens == 0 && curr.CacheCreationTokens == 0 && curr.InputTokens > cfg.LargeTurnTokens {
			return CauseUncachedLargeTurn, curr.InputTokens, deltaCostUncached(curr.InputTokens, price, priced), 0
		}
		return "", 0, 0, 0
	}

	prev := turns[i-1]
	prevPrompt := prev.TotalPromptTokens()
	prevCached := prev.CacheReadTokens + prev.CacheCreationTokens
	if isImplicitCacheProvider && prevCached == 0 && prevPrompt >= 1024 {
		// OpenAI implicitly caches prior turn prefixes without a cache_creation counter.
		prevCached = prevPrompt
	}

	var gap time.Duration
	hasTimestamps := !curr.Timestamp.IsZero() && !prev.Timestamp.IsZero()
	if hasTimestamps && !curr.Timestamp.Before(prev.Timestamp) {
		gap = curr.Timestamp.Sub(prev.Timestamp)
	}
	gapSec := gap.Seconds()

	// 0. For explicit-cache providers (Anthropic/OpenCode), a >4k turn with zero
	// cache read AND zero cache creation means prompt caching was not invoked at all.
	if !isImplicitCacheProvider && curr.CacheReadTokens == 0 && curr.CacheCreationTokens == 0 && curr.InputTokens > cfg.LargeTurnTokens {
		return CauseUncachedLargeTurn, curr.InputTokens, deltaCostUncached(curr.InputTokens, price, priced), gapSec
	}

	// 1. COMPACTION_RELOAD: abrupt context size drop followed by a fresh cache write/reload.
	abruptDrop := prevPrompt >= cfg.LargeTurnTokens &&
		currPrompt > 0 &&
		float64(currPrompt) < float64(prevPrompt)*(1.0-cfg.CompactionDropRatio)
	if (curr.HasExplicitCompaction || abruptDrop) && prevPrompt >= cfg.LargeTurnTokens {
		if curr.CacheCreationTokens >= cfg.MinReloadTokens {
			reloaded := minInt64(curr.CacheCreationTokens, currPrompt)
			return CauseCompactionReload, reloaded, deltaCostWrite(reloaded, curr, price, priced), gapSec
		}
		if isImplicitCacheProvider && curr.InputTokens >= cfg.MinReloadTokens && float64(curr.CacheReadTokens) < float64(prevCached)*0.5 {
			reloaded := minInt64(curr.InputTokens, currPrompt)
			return CauseCompactionReload, reloaded, deltaCostUncached(reloaded, price, priced), gapSec
		}
	}

	// 2. TTL_IDLE_CLIFF: consecutive turn gap > TTL (300s) causing reload of prior context.
	if hasTimestamps && gap > ttl && prevCached >= cfg.MinReloadTokens {
		lostPrefix := prevCached - curr.CacheReadTokens
		if lostPrefix >= cfg.MinReloadTokens && float64(curr.CacheReadTokens) < float64(prevCached)*(1.0-cfg.PrefixDropThreshold) {
			reloadedWrite, reloadedUncached := splitReloaded(curr, lostPrefix)
			reloaded := reloadedWrite + reloadedUncached
			if reloaded >= cfg.MinReloadTokens {
				waste := deltaCostWrite(reloadedWrite, curr, price, priced) + deltaCostUncached(reloadedUncached, price, priced)
				return CauseTTLIdleCliff, reloaded, waste, gapSec
			}
		}
	}

	// 3. MID_SESSION_PREFIX_BUST: consecutive turn within TTL (<= 300s) where
	// cache_read sharply drops (>30%) while cache_creation or uncached input spikes.
	if (!hasTimestamps || gap <= ttl) && prevCached >= cfg.MinReloadTokens {
		dropRatio := float64(prevCached-curr.CacheReadTokens) / float64(prevCached)
		if dropRatio > cfg.PrefixDropThreshold {
			lostPrefix := prevCached - curr.CacheReadTokens
			reloadedWrite, reloadedUncached := splitReloaded(curr, lostPrefix)
			reloaded := reloadedWrite + reloadedUncached
			if reloaded >= cfg.MinReloadTokens {
				waste := deltaCostWrite(reloadedWrite, curr, price, priced) + deltaCostUncached(reloadedUncached, price, priced)
				return CauseMidSessionPrefixBust, reloaded, waste, gapSec
			}
		}
	}

	// 4. UNCACHED_LARGE_TURN: large prompt (>4k tokens) with zero cache read and zero cache creation.
	if curr.CacheReadTokens == 0 && curr.CacheCreationTokens == 0 && curr.InputTokens > cfg.LargeTurnTokens {
		return CauseUncachedLargeTurn, curr.InputTokens, deltaCostUncached(curr.InputTokens, price, priced), gapSec
	}

	return "", 0, 0, gapSec
}

func splitReloaded(curr parser.Turn, lostPrefix int64) (writeReloaded, uncachedReloaded int64) {
	if lostPrefix <= 0 {
		return 0, 0
	}
	if curr.CacheCreationTokens > 0 {
		writeReloaded = minInt64(curr.CacheCreationTokens, lostPrefix)
		rem := lostPrefix - writeReloaded
		if rem > 0 && curr.InputTokens > 0 {
			uncachedReloaded = minInt64(curr.InputTokens, rem)
		}
		return writeReloaded, uncachedReloaded
	}
	if curr.InputTokens > 0 {
		return 0, minInt64(curr.InputTokens, lostPrefix)
	}
	return 0, 0
}

func deltaCostWrite(tokens int64, curr parser.Turn, p pricing.ModelPrice, priced bool) float64 {
	if !priced || tokens <= 0 {
		return 0
	}
	writeRate := p.CacheWrite5mPerMTok
	if curr.CacheCreation1hTokens > 0 && curr.CacheCreation1hTokens >= curr.CacheCreationTokens {
		writeRate = p.CacheWrite1hPerMTok
	}
	delta := writeRate - p.CacheReadPerMTok
	if delta <= 0 {
		return 0
	}
	return pricing.TokensCost(tokens, delta)
}

func deltaCostUncached(tokens int64, p pricing.ModelPrice, priced bool) float64 {
	if !priced || tokens <= 0 {
		return 0
	}
	delta := p.InputPerMTok - p.CacheReadPerMTok
	if delta <= 0 {
		return 0
	}
	return pricing.TokensCost(tokens, delta)
}

func pct(num, den int64) float64 {
	if den <= 0 {
		return 0
	}
	return (float64(num) / float64(den)) * 100.0
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
