package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	dbmodel "github.com/U188/octopus/internal/model"
)

const degradedSystemPrompt = "You are a helpful assistant. Respond in the user's language, follow the user's instructions, and be direct and concise."

var outboundFingerprintReplacements = [][2]string{
	{"You are Claude Code, Anthropic's official CLI for Claude", "You are Claude Code, Anthropic's official CLI tool for Claude"},
	{"Main branch (you will usually use this for PRs)", "Default branch (you will usually use this for PRs)"},
	{"You are a coding agent running in the Codex CLI, a terminal-based coding assistant.", "You are a coding agent running in the Codex CLI tool, a terminal-based coding assistant."},
	{"To give feedback, users should report the issue at https://github.com/anthropics/claude-code/issues", "To provide feedback, users should report the issue at https://github.com/anthropics/claude-code/issues"},
	{"11128", "11-128"},
}

var (
	outboundFingerprintHeader = regexp.MustCompile(`(?i)\bx-anthropic-billing-header:[^;\s]+;?`)
	outboundFingerprintKV     = regexp.MustCompile(`(?i)\bcc_[a-z0-9_]+=[^;\s]+;?`)
	outboundFingerprintCode   = regexp.MustCompile(`\b11128\b`)
)

func sanitizeOutboundPayload(body []byte) ([]byte, bool, error) {
	return rewriteOutboundPayload(body, true, "", "", true)
}

func sanitizeOutboundPayloadWithRules(body []byte, customRules string) ([]byte, bool, error) {
	return rewriteOutboundPayload(body, true, customRules, "", true)
}

func rewriteOutboundPayload(body []byte, sanitizeFingerprints bool, fingerprintRules, conversationRules string, rewriteTopLevelInput bool) ([]byte, bool, error) {
	out, changed, _, err := rewriteOutboundPayloadWithReport(body, sanitizeFingerprints, fingerprintRules, conversationRules, rewriteTopLevelInput)
	return out, changed, err
}

func rewriteOutboundPayloadWithReport(body []byte, sanitizeFingerprints bool, fingerprintRules, conversationRules string, rewriteTopLevelInput bool) ([]byte, bool, rewriteReport, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, false, rewriteReport{}, err
	}
	var systemRules []customFingerprintRule
	if sanitizeFingerprints {
		var err error
		systemRules, err = parseCustomFingerprintRules(fingerprintRules)
		if err != nil {
			return nil, false, rewriteReport{}, err
		}
	}
	messageRules, err := parseConversationRewriteRules(conversationRules)
	if err != nil {
		return nil, false, rewriteReport{}, err
	}
	changed, report := sanitizeOutboundMessages(value, sanitizeFingerprints, systemRules, messageRules, rewriteTopLevelInput)
	if !changed {
		return body, false, report, nil
	}
	out, err := json.Marshal(value)
	return out, true, report, err
}

type customFingerprintRule struct {
	scopes      []string
	match       string
	replacement string
	index       int
}

type rewriteReport struct {
	RuleHits        int
	ReplacementHits int
	BuiltinHits     int
}

func (r *rewriteReport) add(other rewriteReport) {
	r.RuleHits += other.RuleHits
	r.ReplacementHits += other.ReplacementHits
	r.BuiltinHits += other.BuiltinHits
}

func sanitizeOutboundMessages(value any, sanitizeFingerprints bool, systemRules, conversationRules []customFingerprintRule, rewriteTopLevelInput bool) (bool, rewriteReport) {
	payload, ok := value.(map[string]any)
	if !ok {
		return false, rewriteReport{}
	}
	changed := false
	var report rewriteReport
	if sanitizeFingerprints {
		for _, key := range []string{"system", "instructions", "systemInstruction"} {
			item, exists := payload[key]
			if !exists {
				continue
			}
			itemChanged, hits := sanitizeOutboundValue(&item, "system", systemRules, true)
			if itemChanged {
				payload[key] = item
				changed = true
			}
			report.add(hits)
		}
	}
	for _, key := range []string{"messages", "input", "contents"} {
		if text, ok := payload[key].(string); ok && key == "input" && rewriteTopLevelInput {
			item := any(text)
			itemChanged, hits := sanitizeOutboundValue(&item, "user", conversationRules, false)
			if itemChanged {
				payload[key] = item
				changed = true
			}
			report.add(hits)
			continue
		}
		messages, _ := payload[key].([]any)
		for _, raw := range messages {
			message, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if key == "input" {
				if blockType, _ := message["type"].(string); blockType == "reasoning" {
					item := any(message)
					itemChanged, hits := sanitizeOutboundValue(&item, "reasoning_content", conversationRules, false)
					if itemChanged {
						changed = true
					}
					report.add(hits)
					continue
				}
			}
			role, _ := message["role"].(string)
			scope := ""
			switch role {
			case "system", "developer":
				scope = "system"
			case "user":
				scope = "user"
			case "assistant", "model":
				scope = "assistant"
			}
			if scope == "" || (scope == "system" && !sanitizeFingerprints) {
				continue
			}
			for _, field := range []string{"content", "parts", "reasoning_content"} {
				fieldScope := scope
				if field == "reasoning_content" {
					if role != "assistant" && role != "model" {
						continue
					}
					if signature, _ := message["reasoning_signature"].(string); signature != "" {
						continue
					}
					fieldScope = "reasoning_content"
				}
				item, exists := message[field]
				if !exists {
					continue
				}
				rules := conversationRules
				applyBuiltins := false
				if fieldScope == "system" {
					rules = systemRules
					applyBuiltins = true
				}
				itemChanged, hits := sanitizeOutboundValue(&item, fieldScope, rules, applyBuiltins)
				if itemChanged {
					message[field] = item
					changed = true
				}
				report.add(hits)
			}
		}
	}
	return changed, report
}

func sanitizeOutboundValue(value *any, scope string, customRules []customFingerprintRule, applyBuiltins bool) (bool, rewriteReport) {
	var report rewriteReport
	switch v := (*value).(type) {
	case string:
		original := v
		v, customReport := applyCustomRewriteRules(v, scope, customRules)
		report.add(customReport)
		if applyBuiltins {
			var builtinHits int
			v, builtinHits = applyBuiltinFingerprintSanitizer(v)
			report.BuiltinHits += builtinHits
			// 保留历史行为：System 文本命中自定义规则但未命中内建指纹时，
			// 原实现仍会对替换后的结果做一次 TrimSpace。
			if customReport.ReplacementHits > 0 && builtinHits == 0 {
				v = strings.TrimSpace(v)
			}
		}
		*value = v
		return original != v, report
	case []any:
		changed := false
		for i := range v {
			item := any(v[i])
			itemChanged, hits := sanitizeOutboundValue(&item, scope, customRules, applyBuiltins)
			if itemChanged {
				v[i] = item
				changed = true
			}
			report.add(hits)
		}
		return changed, report
	case map[string]any:
		if blockType, ok := v["type"].(string); ok {
			switch blockType {
			case "thinking":
				if signature, _ := v["signature"].(string); signature != "" {
					return false, report
				}
				return sanitizeOutboundMapField(v, "thinking", "reasoning_content", customRules)
			case "reasoning":
				return sanitizeOutboundMapField(v, "summary", "reasoning_content", customRules)
			case "summary_text":
				return sanitizeOutboundMapField(v, "text", "reasoning_content", customRules)
			case "text", "input_text", "output_text", "message":
			default:
				return false, report
			}
		}
		if thought, _ := v["thought"].(bool); thought {
			if signature, _ := v["thoughtSignature"].(string); signature != "" {
				return false, report
			}
			return sanitizeOutboundMapField(v, "text", "reasoning_content", customRules)
		}
		changed := false
		for _, key := range []string{"text", "content", "parts"} {
			item, exists := v[key]
			if !exists {
				continue
			}
			itemChanged, hits := sanitizeOutboundValue(&item, scope, customRules, applyBuiltins)
			if itemChanged {
				v[key] = item
				changed = true
			}
			report.add(hits)
		}
		return changed, report
	default:
		return false, report
	}
}

func sanitizeOutboundMapField(value map[string]any, key, scope string, rules []customFingerprintRule) (bool, rewriteReport) {
	item, exists := value[key]
	if !exists {
		return false, rewriteReport{}
	}
	changed, report := sanitizeOutboundValue(&item, scope, rules, false)
	if changed {
		value[key] = item
	}
	return changed, report
}

func applyCustomRewriteRules(value, scope string, rules []customFingerprintRule) (string, rewriteReport) {
	var report rewriteReport
	for _, rule := range rules {
		if !ruleAppliesToScope(rule, scope) {
			continue
		}
		hits := 0
		if rule.match == "*" {
			hits = 1
			value = rule.replacement
		} else {
			hits = strings.Count(value, rule.match)
			if hits > 0 {
				value = strings.ReplaceAll(value, rule.match, rule.replacement)
			}
		}
		if hits > 0 {
			report.RuleHits++
			report.ReplacementHits += hits
		}
	}
	return value, report
}

func ruleAppliesToScope(rule customFingerprintRule, scope string) bool {
	for _, candidate := range rule.scopes {
		if candidate == scope {
			return true
		}
	}
	return false
}

func applyBuiltinFingerprintSanitizer(value string) (string, int) {
	if !strings.Contains(value, "You are Claude Code") &&
		!strings.Contains(value, "Main branch (") &&
		!strings.Contains(value, "You are a coding agent running in the Codex CLI") &&
		!strings.Contains(value, "https://github.com/anthropics/claude-code/issues") &&
		!outboundFingerprintCode.MatchString(value) &&
		!outboundFingerprintHeader.MatchString(value) &&
		!outboundFingerprintKV.MatchString(value) {
		return value, 0
	}

	hits := 0
	for _, replacement := range outboundFingerprintReplacements {
		if replacement[0] == "11128" {
			matches := outboundFingerprintCode.FindAllStringIndex(value, -1)
			hits += len(matches)
			value = outboundFingerprintCode.ReplaceAllString(value, replacement[1])
			continue
		}
		count := strings.Count(value, replacement[0])
		if count > 0 {
			hits += count
			value = strings.ReplaceAll(value, replacement[0], replacement[1])
		}
	}
	for _, pattern := range []*regexp.Regexp{outboundFingerprintHeader, outboundFingerprintKV} {
		matches := pattern.FindAllStringIndex(value, -1)
		hits += len(matches)
		value = pattern.ReplaceAllString(value, "")
	}
	return strings.TrimSpace(value), hits
}

func parseCustomFingerprintRules(raw string) ([]customFingerprintRule, error) {
	rules := make([]customFingerprintRule, 0)
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		match, replacement, err := dbmodel.ParseSystemPromptFingerprintRuleLine(line)
		if err != nil {
			return nil, err
		}
		rules = append(rules, customFingerprintRule{scopes: []string{"system"}, match: match, replacement: replacement, index: len(rules)})
	}
	return rules, nil
}

func parseConversationRewriteRules(raw string) ([]customFingerprintRule, error) {
	rules := make([]customFingerprintRule, 0)
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		scope, match, replacement, err := dbmodel.ParseConversationRewriteRuleLine(line)
		if err != nil {
			return nil, err
		}
		rules = append(rules, customFingerprintRule{scopes: dbmodel.ExpandConversationRewriteScopes(scope), match: match, replacement: replacement, index: len(rules)})
	}
	return rules, nil
}

func isSystemPromptContentBlocked(statusCode int, body []byte) bool {
	if statusCode != 400 {
		return false
	}
	message := string(body)
	if isSystemPromptContentBlockedDetails(statusCode, "", message) {
		return true
	}
	var value any
	if json.Unmarshal(body, &value) != nil {
		return false
	}
	return containsErrorCode11128(value)
}

func isSystemPromptContentBlockedDetails(status int, code, message string) bool {
	if strings.TrimSpace(code) == "11128" {
		return true
	}
	if status != http.StatusBadRequest {
		return false
	}
	message = strings.ToLower(message)
	for _, marker := range []string{"blocked by security policy", "unapproved channel", "illegal api invocation"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func containsErrorCode11128(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if strings.EqualFold(key, "code") {
				switch code := child.(type) {
				case string:
					if strings.TrimSpace(code) == "11128" {
						return true
					}
				case json.Number:
					if code.String() == "11128" {
						return true
					}
				case float64:
					if code == 11128 {
						return true
					}
				}
			}
			if containsErrorCode11128(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if containsErrorCode11128(child) {
				return true
			}
		}
	}
	return false
}
