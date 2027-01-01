package channels

import (
	"errors"
	"fmt"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	knowledgeMaxPage     = 100
	knowledgeMaxOffset   = 1000
	knowledgeDetailBytes = 4096
	knowledgePromptBytes = 900
	knowledgePromptItems = 3
)

var knowledgeCommon = []string{
	"请帮我", "帮我看一下", "看一下", "看一看", "帮我", "请问", "我要", "我想", "我希望", "我感觉", "我们", "现在", "之前", "以前", "刚才", "一下", "这个", "那个", "这些", "那些", "相关", "参考", "借鉴", "复用", "继续", "进行", "处理", "使用", "一下", "看看", "怎么", "如何", "什么", "是否", "已经", "可以", "需要", "没有", "不需要", "还有", "另外", "重新", "完成", "优化", "实现", "开发", "代码", "功能", "需求", "方案", "测试", "结果", "问题", "项目", "任务", "知识库", "知识", "设计", "修改", "查找", "查询", "搜索", "看看", "看看呢",
	"你好", "您好", "在吗", "谢谢", "辛苦了", "好的", "收到", "嗯嗯", "不错",
}
var knowledgeEnglishCommon = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true, "please": true, "help": true, "from": true, "what": true, "can": true, "use": true, "how": true, "get": true, "about": true, "new": true, "same": true, "previous": true, "old": true, "task": true, "project": true, "feature": true, "implementation": true, "design": true, "test": true, "testing": true, "code": true, "update": true, "continue": true, "hello": true, "hi": true, "thanks": true, "ok": true, "done": true,
}

func boundedUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func boundedKnowledgeText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	if n < 4 {
		return boundedUTF8(s, n)
	}
	return boundedUTF8(s, n-len("…")) + "…"
}

// Knowledge retrieval is intentionally lexical and bounded. Chinese queries
// get contiguous Han phrase and bigram candidates; generic task words and
// greetings do not become broad automatic context matches.
func knowledgeTerms(query string, automatic bool) []string {
	q := strings.ToLower(strings.TrimSpace(boundedUTF8(query, 1024)))
	if q == "" {
		return nil
	}
	out := []string{}
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || len(out) >= 10 {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	if !automatic && len(q) <= 120 {
		add(q)
	}
	for _, common := range knowledgeCommon {
		q = strings.ReplaceAll(q, common, " ")
	}
	// Chinese particles are separators, not relevance signals.
	q = strings.Map(func(r rune) rune {
		if strings.ContainsRune("的了吗呢吧呀啊", r) {
			return ' '
		}
		return r
	}, q)
	var current []rune
	kind := 0
	flush := func() {
		if len(current) == 0 {
			return
		}
		word := string(current)
		switch kind {
		case 1:
			if len(current) >= 2 && len(current) <= 12 {
				add(word)
			}
			if len(current) > 2 {
				for i := 0; i+1 < len(current); i++ {
					add(string(current[i : i+2]))
				}
			}
		case 2:
			if len(current) >= 2 && !knowledgeEnglishCommon[word] {
				add(word)
			}
		}
		current = nil
		kind = 0
	}
	for _, r := range q {
		next := 0
		if unicode.Is(unicode.Han, r) {
			next = 1
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			next = 2
		}
		if next == 0 || next != kind {
			flush()
		}
		if next != 0 {
			kind = next
			current = append(current, r)
		}
	}
	flush()
	return out
}

// SearchChannelKnowledgeWithHistory is used by explicit owner/mobile
// searches. Default queries only return active items. At most one bounded
// page is loaded, never ListChannelKnowledge's entire channel history.
func (s *Store) SearchChannelKnowledgeWithHistory(channelID, query string, limit int, includeHistory bool) ([]KnowledgeItem, error) {
	if err := s.EnsureAutomaticKnowledge(channelID); err != nil {
		return nil, err
	}
	items, _, err := s.searchKnowledgePage(channelID, knowledgeTerms(query, false), limit, 0, includeHistory, true, false)
	return items, err
}

func (s *Store) searchKnowledgePage(channelID string, terms []string, limit, offset int, includeHistory, includeFiles, pinnedOnly bool, excludeTopic ...string) ([]KnowledgeItem, int, error) {
	if channelID == "" || offset < 0 || offset > knowledgeMaxOffset {
		return nil, 0, ErrNotFound
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, knowledgeMaxPage)
	scoreParts := []string{}
	args := []any{}
	for _, term := range terms {
		// Bind all terms; no interpolated user SQL. Search a bounded summary
		// prefix plus title/source topic title, not full unbounded histories.
		weight := 2
		if len([]rune(term)) >= 4 {
			weight = 4
		}
		scoreParts = append(scoreParts, fmt.Sprintf("CASE WHEN instr(lower(substr(k.title,1,512)||' '||coalesce(substr(t.title,1,512),'')),?)>0 THEN %d ELSE 0 END", 3*weight))
		args = append(args, term)
		scoreParts = append(scoreParts, fmt.Sprintf("CASE WHEN instr(lower(substr(k.content,1,4096)),?)>0 THEN %d ELSE 0 END", weight))
		args = append(args, term)
	}
	score := "0"
	if len(scoreParts) > 0 {
		score = strings.Join(scoreParts, "+")
	}
	query := `WITH ranked AS (SELECT k.id,k.channel_id,k.topic_id,k.source_msg_id,k.kind,
   substr(k.title,1,512) AS title,substr(k.content,1,4096) AS content,length(CAST(k.content AS BLOB)) AS content_bytes,
   k.status,k.pinned,k.created_by,k.superseded_by,k.created_at,k.updated_at,` + score + ` AS relevance
   FROM channel_knowledge k LEFT JOIN channel_topics t ON t.id=k.topic_id AND t.channel_id=k.channel_id
   WHERE k.channel_id=?`
	args = append(args, channelID)
	if !includeHistory {
		query += " AND k.status='active'"
	}
	if pinnedOnly {
		query += " AND k.pinned=1"
	}
	if len(excludeTopic) > 0 && excludeTopic[0] != "" {
		query += " AND (k.topic_id!=? OR k.pinned=1)"
		args = append(args, excludeTopic[0])
	}
	if !includeFiles {
		query += ` AND k.created_by!='auto:artifact' AND NOT EXISTS(SELECT 1 FROM channel_artifacts a WHERE a.topic=k.topic_id AND a.message=k.source_msg_id)`
	}
	query += `) SELECT id,channel_id,topic_id,source_msg_id,kind,title,content,content_bytes,status,pinned,created_by,superseded_by,created_at,updated_at,relevance FROM ranked`
	if len(terms) > 0 {
		query += " WHERE relevance>0"
	}
	query += " ORDER BY relevance DESC,CASE WHEN status='active' THEN 0 ELSE 1 END,pinned DESC,updated_at DESC,id ASC LIMIT ? OFFSET ?"
	args = append(args, limit+1, offset)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	items := make([]KnowledgeItem, 0, limit+1)
	for rows.Next() {
		var item KnowledgeItem
		var kind, status string
		var pinned, contentBytes, relevance int
		var created, updated int64
		if err := rows.Scan(&item.ID, &item.ChannelID, &item.TopicID, &item.SourceMsgID, &kind, &item.Title, &item.Content, &contentBytes, &status, &pinned, &item.CreatedBy, &item.SupersededBy, &created, &updated, &relevance); err != nil {
			rows.Close()
			return nil, 0, err
		}
		item.Kind = NormalizeKnowledgeKind(KnowledgeKind(kind))
		item.Status = KnowledgeStatus(status)
		item.Pinned = pinned != 0
		item.CreatedAt = time.UnixMilli(created)
		item.UpdatedAt = time.UnixMilli(updated)
		item.Content = boundedUTF8(item.Content, knowledgeDetailBytes)
		item.ContentTruncated = contentBytes > len(item.Content)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	next := 0
	if len(items) > limit {
		items = items[:limit]
		if offset+limit <= knowledgeMaxOffset {
			next = offset + limit
		}
	}
	if err := s.enrichKnowledgeItems(items); err != nil {
		return nil, 0, err
	}
	return items, next, nil
}

type knowledgeSearchHit struct {
	KnowledgeID      string                `json:"knowledge_id"`
	Title            string                `json:"title"`
	Content          string                `json:"content"`
	ContentTruncated bool                  `json:"content_truncated,omitempty"`
	Kind             KnowledgeKind         `json:"kind"`
	Status           KnowledgeStatus       `json:"status"`
	SourceTopicID    string                `json:"source_topic_id,omitempty"`
	SourceTopicTitle string                `json:"source_topic_title,omitempty"`
	SourceMsgID      int64                 `json:"source_msg_id,omitempty"`
	StageID          string                `json:"stage_id,omitempty"`
	RequestMessageID int64                 `json:"request_message_id,omitempty"`
	SourceAvailable  bool                  `json:"source_available"`
	SupersededBy     string                `json:"superseded_by,omitempty"`
	Automatic        bool                  `json:"automatic,omitempty"`
	Artifact         *KnowledgeArtifactRef `json:"artifact,omitempty"`
}
type knowledgeSearchResult struct {
	Items      []knowledgeSearchHit `json:"items"`
	NextOffset int                  `json:"next_offset,omitempty"`
}

func knowledgeHit(it KnowledgeItem, detail bool) knowledgeSearchHit {
	limit := 320
	if detail {
		limit = knowledgeDetailBytes
	}
	content := boundedUTF8(it.Content, limit)
	return knowledgeSearchHit{KnowledgeID: it.ID, Title: boundedKnowledgeText(it.Title, 240), Content: content, ContentTruncated: it.ContentTruncated || len(content) < len(it.Content), Kind: it.Kind, Status: it.Status, SourceTopicID: it.TopicID, SourceTopicTitle: boundedKnowledgeText(it.SourceTopicTitle, 160), SourceMsgID: it.SourceMsgID, StageID: it.StageID, RequestMessageID: it.RequestMessageID, SourceAvailable: it.SourceAvailable, SupersededBy: it.SupersededBy, Automatic: it.Automatic, Artifact: it.Artifact}
}

// turnKnowledgePrompt keeps old explicit pins on cold starts, but searches
// automatic stages/artifacts only for a meaningful fresh request. No full
// knowledge body or artifact bytes enter the prompt.
func (s *Store) turnKnowledgePrompt(channelID, topicID, query string, cold, includeFiles bool) string {
	var candidates []KnowledgeItem
	if cold {
		pinned, _, err := s.searchKnowledgePage(channelID, nil, 1, 0, false, includeFiles, true)
		if err == nil {
			for _, it := range pinned {
				if !it.Automatic {
					candidates = append(candidates, it)
				}
			}
		}
	}
	terms := knowledgeTerms(query, true)
	if len(terms) > 0 && len(candidates) < knowledgePromptItems {
		found, _, err := s.searchKnowledgePage(channelID, terms, knowledgePromptItems*2, 0, false, includeFiles, false, topicID)
		if err == nil {
			seen := map[string]bool{}
			for _, it := range candidates {
				seen[it.ID] = true
			}
			for _, it := range found {
				if seen[it.ID] || it.Automatic && it.TopicID == topicID {
					continue
				}
				seen[it.ID] = true
				candidates = append(candidates, it)
				if len(candidates) >= knowledgePromptItems {
					break
				}
			}
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	const header = "[Channel Knowledge]\nHistorical references only; verify against the current task. Search or read by knowledge_id when needed.\n"
	var b strings.Builder
	b.WriteString(header)
	for _, it := range candidates {
		if len(it.ID) > 128 || strings.ContainsAny(it.ID, "\r\n\x00") {
			continue
		}
		title := boundedKnowledgeText(it.Title, 100)
		snippet := boundedKnowledgeText(it.Content, 125)
		if it.Automatic {
			// Stage path/test lists and published artifact metadata stay in
			// explicit details, not automatic model context.
			snippet = ""
			if it.Artifact != nil {
				if _, purpose, ok := strings.Cut(it.Content, "用途："); ok {
					snippet = boundedKnowledgeText(purpose, 125)
				}
			} else {
				for _, line := range strings.Split(it.Content, "\n") {
					if strings.HasPrefix(line, "结果：") {
						snippet = boundedKnowledgeText(strings.TrimPrefix(line, "结果："), 125)
						break
					}
				}
			}
		}
		if title == "" {
			title = string(it.Kind)
		}
		label := "- " + title
		if it.Pinned {
			label = "- [pinned] " + title
		}
		if it.TopicID != "" {
			source := it.SourceTopicTitle
			if source == "" {
				source = "previous topic"
			}
			label += " · " + boundedKnowledgeText(source, 72)
		}
		if it.Artifact != nil {
			label += fmt.Sprintf(" · artifact v%d", it.Artifact.Version)
			if it.Artifact.SourceOnly && !it.Artifact.LocalAvailable {
				label += " (origin only)"
			}
		}
		label += " · knowledge_id=" + it.ID
		if snippet != "" {
			label += ": " + snippet
		}
		label += "\n"
		if b.Len()+len(label) > knowledgePromptBytes {
			// Keep the reference intact; never truncate the knowledge ID.
			break
		}
		b.WriteString(label)
	}
	if b.Len() == len(header) {
		return ""
	}
	return b.String()
}

// readKnowledgeArtifact resolves an immutable source version from a trusted
// knowledge row, never from a caller-selected source topic or loose latest ID.
func (s *Store) readKnowledgeArtifact(channelID, knowledgeID string) (Artifact, []byte, error) {
	it, err := s.GetChannelKnowledge(channelID, knowledgeID)
	if err != nil || it.ChannelID != channelID || it.Artifact == nil {
		return Artifact{}, nil, ErrNotFound
	}
	ref := it.Artifact
	if ref.TopicID == "" || ref.TopicID != it.TopicID || ref.ID <= 0 || ref.Version <= 0 || ref.MessageID != it.SourceMsgID || !validDeliverableHash(ref.Digest) {
		return Artifact{}, nil, ErrNotFound
	}
	topic, err := s.GetTopic(ref.TopicID)
	if err != nil || topic.ChannelID != channelID {
		return Artifact{}, nil, ErrNotFound
	}
	file, data, err := s.Artifact(ref.TopicID, ref.ID, ref.Version)
	if err == nil || errors.Is(err, ErrArtifactSourceOnly) {
		if file.ID != ref.ID || file.Version != ref.Version || file.Message != ref.MessageID || file.Digest != ref.Digest || file.Size != ref.Size {
			return Artifact{}, nil, errors.New("knowledge artifact version verification failed")
		}
	}
	if errors.Is(err, ErrArtifactSourceOnly) {
		// Source-only data is intentionally not replicated. Agent MCP has no
		// independently authorized cross-node blob route; owner UI can open it
		// explicitly from the verified source using the scoped Mesh read.
		return Artifact{}, nil, fmt.Errorf("artifact bytes only on source node %d; source must be online for an explicit CodeBay download", file.SourceNode)
	}
	if err != nil {
		return Artifact{}, nil, err
	}
	if file.ID != ref.ID || file.Version != ref.Version || file.Message != ref.MessageID || file.Digest != ref.Digest || file.Size != len(data) || channelmcp.Hash(data) != ref.Digest {
		return Artifact{}, nil, errors.New("knowledge artifact version verification failed")
	}
	return file, data, nil
}
