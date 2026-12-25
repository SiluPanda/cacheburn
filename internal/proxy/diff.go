package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// DiffStatus describes whether two consecutive API payloads preserved their cacheable prefix.
type DiffStatus string

const (
	StatusBaseline     DiffStatus = "BASELINE"
	StatusIdentical    DiffStatus = "IDENTICAL"
	StatusPrefixIntact DiffStatus = "PREFIX_INTACT"
	StatusPrefixBusted DiffStatus = "PREFIX_BUSTED"
)

// BreakReason classifies why a prompt-cache prefix broke between consecutive requests.
type BreakReason string

const (
	ReasonCleanAppend          BreakReason = "CLEAN_APPEND"
	ReasonToolListReorder      BreakReason = "TOOL_LIST_REORDER"
	ReasonToolSchemaMutated    BreakReason = "TOOL_SCHEMA_MUTATED"
	ReasonSystemTimestampDrift BreakReason = "SYSTEM_TIMESTAMP_DRIFT"
	ReasonSystemPromptMutated  BreakReason = "SYSTEM_PROMPT_MUTATED"
	ReasonMessageHistoryMutated BreakReason = "MESSAGE_HISTORY_MUTATED"
	ReasonModelChanged         BreakReason = "MODEL_CHANGED"
	ReasonPrefixFieldMutated   BreakReason = "PREFIX_FIELD_MUTATED"
	ReasonRawBytesDiverged     BreakReason = "RAW_BYTES_DIVERGED"
)

// PrefixDiff captures the byte-exact comparison between two consecutive request payloads.
type PrefixDiff struct {
	Status               DiffStatus  `json:"status"`
	Reason               BreakReason `json:"reason,omitempty"`
	ByteOffset           int         `json:"byte_offset"`
	JSONPath             string      `json:"json_path,omitempty"`
	Summary              string      `json:"summary"`
	PrevBytes            int         `json:"prev_bytes"`
	CurrBytes            int         `json:"curr_bytes"`
	RetainedBytes        int         `json:"retained_bytes"`
	RetainedPct          float64     `json:"retained_pct"`
	InvalidatedBytes     int         `json:"invalidated_bytes"`
	EstInvalidatedTokens int         `json:"est_invalidated_tokens"`
	AppendedMessages     int         `json:"appended_messages,omitempty"`
	PrevSnippet          string      `json:"prev_snippet,omitempty"`
	CurrSnippet          string      `json:"curr_snippet,omitempty"`
}

var (
	timestampPattern = regexp.MustCompile(`\b20\d{2}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?)?|\b\d{2}:\d{2}:\d{2}\b`)
	secretPattern    = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{12,}|ghp_[a-z0-9]{16,}|gho_[a-z0-9]{16,}|akia[0-9a-z]{16}|bearer\s+[a-z0-9._-]{12,})`)
)

// DiffPrefix compares two consecutive JSON API request bodies in memory and
// identifies either clean prefix preservation or the exact byte offset and
// JSON path where the cached prefix mutated.
func DiffPrefix(prev, curr []byte) PrefixDiff {
	if len(prev) == 0 {
		return PrefixDiff{
			Status:        StatusBaseline,
			Summary:       "First request recorded as prefix baseline",
			CurrBytes:     len(curr),
			RetainedBytes: len(curr),
			RetainedPct:   100.0,
		}
	}

	if bytes.Equal(prev, curr) {
		return PrefixDiff{
			Status:        StatusIdentical,
			Reason:        ReasonCleanAppend,
			Summary:       "Identical request payload (100% prefix match)",
			PrevBytes:     len(prev),
			CurrBytes:     len(curr),
			RetainedBytes: len(prev),
			RetainedPct:   100.0,
		}
	}

	prevNode, prevErr := parseJSONSpans(prev)
	currNode, currErr := parseJSONSpans(curr)

	// Check for clean conversation append (system, tools, model, and prior messages
	// unchanged; only new messages appended at the tail of messages/input).
	if prevErr == nil && currErr == nil && prevNode.kind == kindObject && currNode.kind == kindObject {
		if appended, ok := isCleanAppend(prev, prevNode, curr, currNode); ok {
			return PrefixDiff{
				Status:           StatusPrefixIntact,
				Reason:           ReasonCleanAppend,
				Summary:          fmt.Sprintf("Prefix intact (+%d new message(s) appended)", appended),
				PrevBytes:        len(prev),
				CurrBytes:        len(curr),
				RetainedBytes:    len(prev),
				RetainedPct:      100.0,
				AppendedMessages: appended,
			}
		}
	}

	offset := firstDiffByte(prev, curr)
	retained := offset
	if retained > len(prev) {
		retained = len(prev)
	}
	retainedPct := 0.0
	if len(prev) > 0 {
		retainedPct = (float64(retained) / float64(len(prev))) * 100.0
	}
	invalidated := len(prev) - retained
	if invalidated < 0 {
		invalidated = 0
	}

	diff := PrefixDiff{
		Status:               StatusPrefixBusted,
		ByteOffset:           offset,
		PrevBytes:            len(prev),
		CurrBytes:            len(curr),
		RetainedBytes:        retained,
		RetainedPct:          retainedPct,
		InvalidatedBytes:     invalidated,
		EstInvalidatedTokens: invalidated / 4,
	}

	if prevErr != nil || currErr != nil {
		diff.JSONPath = "(raw)"
		diff.Reason = ReasonRawBytesDiverged
		diff.Summary = fmt.Sprintf("Raw request bytes diverged at byte %d", offset)
		diff.PrevSnippet = snippetAround(prev, offset, 80)
		diff.CurrSnippet = snippetAround(curr, offset, 80)
		return diff
	}

	currMatch := findDeepestNode(currNode, offset)
	prevMatch := findDeepestNode(prevNode, offset)
	path := ""
	if currMatch != nil && currMatch.path != "" {
		path = currMatch.path
	} else if prevMatch != nil && prevMatch.path != "" {
		path = prevMatch.path
	} else {
		path = "(root)"
	}
	diff.JSONPath = path

	if prevMatch != nil {
		diff.PrevSnippet = sanitizeSnippet(prev[prevMatch.start:prevMatch.end], 96)
	} else {
		diff.PrevSnippet = snippetAround(prev, offset, 80)
	}
	if currMatch != nil {
		diff.CurrSnippet = sanitizeSnippet(curr[currMatch.start:currMatch.end], 96)
	} else {
		diff.CurrSnippet = snippetAround(curr, offset, 80)
	}

	reason, summary := classifyBreak(prev, prevNode, curr, currNode, path, offset, diff.PrevSnippet, diff.CurrSnippet)
	diff.Reason = reason
	diff.Summary = summary
	return diff
}

func isCleanAppend(prev []byte, prevRoot *jsonNode, curr []byte, currRoot *jsonNode) (int, bool) {
	if len(prevRoot.fields) != len(currRoot.fields) {
		return 0, false
	}
	appendedTotal := 0
	sawConversationField := false

	for i := range prevRoot.fields {
		pf := prevRoot.fields[i]
		cf := currRoot.fields[i]
		if pf.key != cf.key {
			return 0, false
		}
		if pf.key == "messages" || pf.key == "input" {
			if pf.node.kind == kindArray && cf.node.kind == kindArray {
				sawConversationField = true
				if len(cf.node.elems) < len(pf.node.elems) {
					return 0, false
				}
				for j := range pf.node.elems {
					pe := pf.node.elems[j]
					ce := cf.node.elems[j]
					if !bytes.Equal(prev[pe.start:pe.end], curr[ce.start:ce.end]) {
						return 0, false
					}
				}
				appendedTotal += len(cf.node.elems) - len(pf.node.elems)
				continue
			}
		}
		if !bytes.Equal(prev[pf.node.start:pf.node.end], curr[cf.node.start:cf.node.end]) {
			return 0, false
		}
	}

	if !sawConversationField {
		return 0, false
	}
	return appendedTotal, true
}

func classifyBreak(prev []byte, prevRoot *jsonNode, curr []byte, currRoot *jsonNode, path string, offset int, prevSnip, currSnip string) (BreakReason, string) {
	switch {
	case strings.HasPrefix(path, "tools"):
		if detail, reordered := detectToolReorder(prev, prevRoot, curr, currRoot, path); reordered {
			return ReasonToolListReorder, fmt.Sprintf("%s reordered at byte %d (%s)", topArrayElemPath(path), offset, detail)
		}
		return ReasonToolSchemaMutated, fmt.Sprintf("Tool schema mutated at %s (byte %d)", path, offset)

	case strings.HasPrefix(path, "system") || strings.HasPrefix(path, "instructions"):
		if timestampPattern.MatchString(prevSnip) && timestampPattern.MatchString(currSnip) {
			return ReasonSystemTimestampDrift, fmt.Sprintf("Dynamic timestamp mutated %s at byte %d", path, offset)
		}
		return ReasonSystemPromptMutated, fmt.Sprintf("System prompt mutated at %s (byte %d)", path, offset)

	case strings.HasPrefix(path, "messages") || strings.HasPrefix(path, "input"):
		if strings.HasPrefix(path, "messages[0]") && isSystemMessage(curr, currRoot) {
			if timestampPattern.MatchString(prevSnip) && timestampPattern.MatchString(currSnip) {
				return ReasonSystemTimestampDrift, fmt.Sprintf("Dynamic timestamp mutated %s at byte %d", path, offset)
			}
			return ReasonSystemPromptMutated, fmt.Sprintf("System message mutated at %s (byte %d)", path, offset)
		}
		return ReasonMessageHistoryMutated, fmt.Sprintf("Prior message history mutated at %s (byte %d)", path, offset)

	case path == "model":
		return ReasonModelChanged, fmt.Sprintf("Model changed at byte %d (%s -> %s)", offset, prevSnip, currSnip)

	default:
		return ReasonPrefixFieldMutated, fmt.Sprintf("Prefix field %s mutated at byte %d", path, offset)
	}
}

func detectToolReorder(prev []byte, prevRoot *jsonNode, curr []byte, currRoot *jsonNode, path string) (string, bool) {
	prevTools := findObjectField(prevRoot, "tools")
	currTools := findObjectField(currRoot, "tools")
	if prevTools == nil || currTools == nil || prevTools.kind != kindArray || currTools.kind != kindArray {
		return "", false
	}
	if len(prevTools.elems) != len(currTools.elems) || len(prevTools.elems) < 2 {
		return "", false
	}

	prevNames := make([]string, len(prevTools.elems))
	currNames := make([]string, len(currTools.elems))
	prevSet := make(map[string]int, len(prevTools.elems))
	currSet := make(map[string]int, len(currTools.elems))
	for i, el := range prevTools.elems {
		name := extractToolName(prev, el)
		prevNames[i] = name
		prevSet[name]++
	}
	for i, el := range currTools.elems {
		name := extractToolName(curr, el)
		currNames[i] = name
		currSet[name]++
	}
	if len(prevSet) != len(currSet) {
		return "", false
	}
	for k, v := range prevSet {
		if currSet[k] != v {
			return "", false
		}
	}
	// Find first differing index.
	for i := range prevNames {
		if prevNames[i] != currNames[i] {
			if prevNames[i] != "" && currNames[i] != "" {
				return fmt.Sprintf("%q -> %q", prevNames[i], currNames[i]), true
			}
			return fmt.Sprintf("index %d order shifted", i), true
		}
	}
	return "", false
}

func extractToolName(data []byte, toolNode *jsonNode) string {
	if toolNode == nil || toolNode.kind != kindObject {
		return ""
	}
	if n := findObjectField(toolNode, "name"); n != nil && n.kind == kindString {
		var s string
		if json.Unmarshal(data[n.start:n.end], &s) == nil {
			return s
		}
	}
	if fn := findObjectField(toolNode, "function"); fn != nil && fn.kind == kindObject {
		if n := findObjectField(fn, "name"); n != nil && n.kind == kindString {
			var s string
			if json.Unmarshal(data[n.start:n.end], &s) == nil {
				return s
			}
		}
	}
	return ""
}

func isSystemMessage(data []byte, root *jsonNode) bool {
	msgs := findObjectField(root, "messages")
	if msgs == nil || msgs.kind != kindArray || len(msgs.elems) == 0 {
		return false
	}
	role := findObjectField(msgs.elems[0], "role")
	if role == nil || role.kind != kindString {
		return false
	}
	var s string
	if json.Unmarshal(data[role.start:role.end], &s) == nil {
		return s == "system" || s == "developer"
	}
	return false
}

func topArrayElemPath(path string) string {
	idx := strings.Index(path, "]")
	if idx > 0 {
		return path[:idx+1]
	}
	return path
}

func firstDiffByte(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func snippetAround(data []byte, offset, maxLen int) string {
	if len(data) == 0 {
		return ""
	}
	if offset > len(data) {
		offset = len(data)
	}
	start := offset - 16
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(data) {
		end = len(data)
	}
	return sanitizeSnippet(data[start:end], maxLen)
}

func sanitizeSnippet(raw []byte, maxLen int) string {
	s := strings.ReplaceAll(string(raw), "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.TrimSpace(s)
	s = secretPattern.ReplaceAllString(s, "[REDACTED]")
	if len(s) > maxLen {
		return s[:maxLen-3] + "..."
	}
	return s
}

// Lightweight byte-span JSON AST parser (zero dependencies, exact byte offsets).

type jsonKind int

const (
	kindObject jsonKind = iota
	kindArray
	kindString
	kindNumber
	kindBool
	kindNull
)

type jsonField struct {
	key      string
	keyStart int
	keyEnd   int
	node     *jsonNode
}

type jsonNode struct {
	kind   jsonKind
	path   string
	start  int
	end    int
	fields []jsonField
	elems  []*jsonNode
}

type spanParser struct {
	data []byte
	pos  int
}

func parseJSONSpans(data []byte) (*jsonNode, error) {
	p := &spanParser{data: data}
	p.skipWS()
	node, err := p.parseValue("")
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.data) {
		return nil, fmt.Errorf("trailing bytes at offset %d", p.pos)
	}
	return node, nil
}

func (p *spanParser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *spanParser) parseValue(path string) (*jsonNode, error) {
	p.skipWS()
	if p.pos >= len(p.data) {
		return nil, fmt.Errorf("unexpected EOF at %d", p.pos)
	}
	switch p.data[p.pos] {
	case '{':
		return p.parseObject(path)
	case '[':
		return p.parseArray(path)
	case '"':
		start := p.pos
		if err := p.skipString(); err != nil {
			return nil, err
		}
		return &jsonNode{kind: kindString, path: path, start: start, end: p.pos}, nil
	case 't':
		return p.parseLiteral(path, "true", kindBool)
	case 'f':
		return p.parseLiteral(path, "false", kindBool)
	case 'n':
		return p.parseLiteral(path, "null", kindNull)
	default:
		return p.parseNumber(path)
	}
}

func (p *spanParser) parseObject(path string) (*jsonNode, error) {
	start := p.pos
	p.pos++ // '{'
	node := &jsonNode{kind: kindObject, path: path, start: start}
	p.skipWS()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		node.end = p.pos
		return node, nil
	}
	for {
		p.skipWS()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, fmt.Errorf("expected object key at %d", p.pos)
		}
		keyStart := p.pos
		if err := p.skipString(); err != nil {
			return nil, err
		}
		keyEnd := p.pos
		var key string
		if err := json.Unmarshal(p.data[keyStart:keyEnd], &key); err != nil {
			return nil, err
		}
		p.skipWS()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, fmt.Errorf("expected ':' at %d", p.pos)
		}
		p.pos++
		childPath := key
		if path != "" {
			childPath = path + "." + key
		}
		val, err := p.parseValue(childPath)
		if err != nil {
			return nil, err
		}
		node.fields = append(node.fields, jsonField{
			key:      key,
			keyStart: keyStart,
			keyEnd:   keyEnd,
			node:     val,
		})
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated object at %d", start)
		}
		if p.data[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.data[p.pos] == '}' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		return nil, fmt.Errorf("unexpected byte %q in object at %d", p.data[p.pos], p.pos)
	}
}

func (p *spanParser) parseArray(path string) (*jsonNode, error) {
	start := p.pos
	p.pos++ // '['
	node := &jsonNode{kind: kindArray, path: path, start: start}
	p.skipWS()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		node.end = p.pos
		return node, nil
	}
	for idx := 0; ; idx++ {
		elemPath := fmt.Sprintf("%s[%d]", path, idx)
		elem, err := p.parseValue(elemPath)
		if err != nil {
			return nil, err
		}
		node.elems = append(node.elems, elem)
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated array at %d", start)
		}
		if p.data[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.data[p.pos] == ']' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		return nil, fmt.Errorf("unexpected byte %q in array at %d", p.data[p.pos], p.pos)
	}
}

func (p *spanParser) skipString() error {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return fmt.Errorf("expected string at %d", p.pos)
	}
	p.pos++
	for p.pos < len(p.data) {
		b := p.data[p.pos]
		if b == '\\' {
			p.pos += 2
			continue
		}
		if b == '"' {
			p.pos++
			return nil
		}
		p.pos++
	}
	return fmt.Errorf("unterminated string")
}

func (p *spanParser) parseLiteral(path, lit string, kind jsonKind) (*jsonNode, error) {
	start := p.pos
	if p.pos+len(lit) > len(p.data) || string(p.data[p.pos:p.pos+len(lit)]) != lit {
		return nil, fmt.Errorf("expected %s at %d", lit, p.pos)
	}
	p.pos += len(lit)
	return &jsonNode{kind: kind, path: path, start: start, end: p.pos}, nil
}

func (p *spanParser) parseNumber(path string) (*jsonNode, error) {
	start := p.pos
	if p.pos < len(p.data) && p.data[p.pos] == '-' {
		p.pos++
	}
	digits := 0
	for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
		p.pos++
		digits++
	}
	if digits == 0 {
		return nil, fmt.Errorf("invalid token at %d", start)
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		p.pos++
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	return &jsonNode{kind: kindNumber, path: path, start: start, end: p.pos}, nil
}

func findObjectField(obj *jsonNode, key string) *jsonNode {
	if obj == nil || obj.kind != kindObject {
		return nil
	}
	for _, f := range obj.fields {
		if f.key == key {
			return f.node
		}
	}
	return nil
}

func findDeepestNode(node *jsonNode, offset int) *jsonNode {
	if node == nil || offset < node.start || offset >= node.end {
		return nil
	}
	switch node.kind {
	case kindObject:
		for _, f := range node.fields {
			if offset >= f.keyStart && offset < f.keyEnd {
				return f.node
			}
			if offset >= f.node.start && offset < f.node.end {
				if deeper := findDeepestNode(f.node, offset); deeper != nil {
					return deeper
				}
				return f.node
			}
		}
	case kindArray:
		for _, el := range node.elems {
			if offset >= el.start && offset < el.end {
				if deeper := findDeepestNode(el, offset); deeper != nil {
					return deeper
				}
				return el
			}
		}
	}
	return node
}
