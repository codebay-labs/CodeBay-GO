package contextengine

import (
	"regexp"
	"strings"
)

// A line can carry several independent constraints. Keep the source text
// verbatim; labels classify evidence without inferring transitions.
type constraints uint8

const (
	timing constraints = 1 << iota
	resources
	lifecycle
	precedence
)

var constraintPatterns = []struct {
	kind    constraints
	pattern *regexp.Regexp
	label   string
}{
	{timing, regexp.MustCompile(`(?i)\b(?:deadlines?|timeouts?|expires?|expiration|timer|clock|timestamp|schedule|scheduler|simultaneous|arrival|ready|duration|ttl|sleep|tick|afterfunc)\b|超时|过期|时钟|同刻|同时|时刻|就绪|到期|时间推进|调度|延迟`), "time"},
	{resources, regexp.MustCompile(`(?i)\b(?:lock|unlock|rlock|runlock|mutex|synchronized|atomic|compareandswap|goroutine|semaphore|concurrent|concurrency|parallel|deadlock|capacity|waitgroup|acquire|release|semaphores?|dependency|dependencies|blocked|critical section|race)\b|并发|互斥|加锁|解锁|依赖|前驱|阻塞|唤醒|释放|并行|抢占|竞态`), "coordination"},
	{lifecycle, regexp.MustCompile(`(?i)\b(?:transitions?|states?|status|epoch|generation|lease|terminal|closed|cancel|cancelled|rollback|retry|idempotent|deduplicate|invariant|invalid|reject|stale|replay|commit)\b|状态|终态|关闭|重开|拒绝|非法|回滚|撤销|租约|幂等|重试|取消|去重|无效|回放|初始|不变`), "transition"},
	{precedence, regexp.MustCompile(`(?i)\b(?:priority|order(ing)?|precedence|supersede[sd]?|revision|obsolete|deprecated|override|replaces?)\b|修订|取代|更正|废弃|顺序|排序|优先|替换|旧版|平手`), "order"},
}

func classifyConstraints(line string) constraints {
	var result constraints
	for _, rule := range constraintPatterns {
		if rule.pattern.MatchString(line) {
			result |= rule.kind
		}
	}
	return result
}

func (c constraints) label() string {
	var names []string
	for _, rule := range constraintPatterns {
		if c&rule.kind != 0 {
			names = append(names, rule.label)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "[" + strings.Join(names, ",") + "] "
}

// These checks are conditional on the observed contract and must not
// introduce policy (e.g. an arbitrary priority order) into the response.
func (c constraints) review() string {
	var hints []string
	if c&timing != 0 {
		hints = append(hints, "Trace competing future events even when work is running. Check the earliest relevant time across arrivals, completions and deadlines, tie handling, expiry boundaries and forward progress.")
	}
	if c&resources != 0 {
		hints = append(hints, "Trace two interleavings and release on failure. Verify atomicity and resource ownership. In dependency graphs, distinguish missing prerequisites, actual cycles and independent work. A path of length zero is not a cycle.")
	}
	if c&lifecycle != 0 {
		hints = append(hints, "Prefer named fields for mutable state, not positional indices. Map every guard and write to the declared field. Trace guard failures, terminal states, duplicates and stale callbacks. Check one full lifecycle including the returned state.")
	}
	if c&precedence != 0 {
		hints = append(hints, "Apply explicit revisions before checking tie order, scope and precedence. Do not combine superseded and current rules.")
	}
	if len(hints) == 0 {
		return ""
	}
	return " Before submitting code, silently test the following where applicable. " + strings.Join(hints, " ")
}

// Extract only flat, explicit field declarations. Nested expressions,
// repeated fields and calls are ambiguous and stay in the source notes.
var flatRecord = regexp.MustCompile(`\(([^()\n]{5,300})\)`)
var fieldInit = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)\s*=\s*(?:-?[0-9]+|[a-zA-Z_][a-zA-Z0-9_]*|""|'')$`)

func fieldOrder(text string) string {
	for _, record := range flatRecord.FindAllStringSubmatch(text, 8) {
		fields := strings.Split(record[1], ",")
		if len(fields) < 3 || len(fields) > 16 {
			continue
		}
		names := make([]string, 0, len(fields))
		seen := map[string]bool{}
		for _, field := range fields {
			pair := fieldInit.FindStringSubmatch(strings.TrimSpace(field))
			if pair == nil || seen[pair[1]] {
				break
			}
			names = append(names, pair[1])
			seen[pair[1]] = true
		}
		if len(names) == len(fields) {
			return strings.Join(names, ", ")
		}
	}
	return ""
}

// Only use the denser target when a file is dominated by numbered copies
// of a declaration. Ordinary source keeps the standard target.
func repeatedSource(raw string) bool {
	if len(raw) > 2<<20 {
		return false
	}
	total, most := 0, 0
	counts := map[string]int{}
	for _, v := range strings.SplitN(raw, "\n", 513) {
		line := strings.TrimSpace(v)
		if len(line) > 320 || !declaration.MatchString(line) {
			continue
		}
		total++
		normalized := numberRun.ReplaceAllString(line, "#")
		if normalized == line {
			continue
		}
		counts[normalized]++
		most = max(most, counts[normalized])
	}
	return most >= 6 && most*4 >= total*3
}
