package channels

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
)

const artifactSchema = `
CREATE TABLE IF NOT EXISTS channel_artifacts(
 topic TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
 message INTEGER PRIMARY KEY REFERENCES channel_messages(id) ON DELETE CASCADE,
 artifact INTEGER NOT NULL,version INTEGER NOT NULL,member TEXT NOT NULL,
 author TEXT NOT NULL,name TEXT NOT NULL,kind TEXT NOT NULL,
 digest TEXT NOT NULL,mime TEXT NOT NULL,description TEXT NOT NULL,body BLOB NOT NULL,
 source_only INTEGER NOT NULL DEFAULT 0,source_node INTEGER NOT NULL DEFAULT 0,body_size INTEGER NOT NULL DEFAULT 0,
 UNIQUE(topic,artifact,version));
 CREATE INDEX IF NOT EXISTS channel_artifact_name ON channel_artifacts(topic,member,name,kind,version DESC);
`

type Artifact struct {
	ID, Message                                   int64
	Version, Size                                 int
	Author, Name, Kind, Digest, Mime, Description string
	SourceOnly                                    bool
	SourceNode                                    int
}

const artifactColumns = "artifact,message,version,CASE WHEN source_only!=0 THEN body_size ELSE length(body) END,author,name,kind,digest,mime,description,source_only,source_node"
const MaxReplicatedArtifact = 2 << 20

var ErrArtifactSourceOnly = fmt.Errorf("artifact bytes are available only on the source node")

func (a *Artifact) fields() []any {
	return []any{&a.ID, &a.Message, &a.Version, &a.Size, &a.Author, &a.Name, &a.Kind, &a.Digest, &a.Mime, &a.Description, &a.SourceOnly, &a.SourceNode}
}

func (s *Store) Artifacts(topic string, patches bool) ([]Artifact, error) {
	rows, err := s.db.Query("SELECT "+artifactColumns+" FROM channel_artifacts WHERE topic=? AND (?=0 OR kind='patch') ORDER BY message DESC", topic, patches)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Artifact{}
	for rows.Next() {
		var a Artifact
		if err = rows.Scan(a.fields()...); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}
func (s *Store) Artifact(topic string, id int64, v int) (Artifact, []byte, error) {
	var a Artifact
	var data []byte
	err := s.db.QueryRow("SELECT "+artifactColumns+",CASE WHEN source_only!=0 THEN coalesce((SELECT body FROM channel_artifact_local WHERE message=channel_artifacts.message),X'') ELSE body END FROM channel_artifacts WHERE topic=? AND artifact=? AND (?=0 OR version=?) ORDER BY version DESC LIMIT 1", topic, id, v, v).Scan(append(a.fields(), &data)...)
	if err == nil && a.SourceOnly && len(data) != a.Size {
		return a, nil, ErrArtifactSourceOnly
	}
	if err == nil && channelmcp.Hash(data) != a.Digest {
		err = fmt.Errorf("artifact digest mismatch")
	}
	return a, data, err
}

// An MCP post is a published message, independent of the in-progress agent
// placeholder. Commit its note and optional blob in the same transaction.
func (s *Store) postShared(topic string, m Member, r WorkTurn, body string, file *Artifact, data []byte, origin ...string) (Message, error) {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()
	now := time.Now()
	msg := Message{ChannelID: m.ChannelID, TopicID: topic, SenderType: SenderMember, SenderID: m.ID, SenderName: m.Label(), SenderHandle: m.Handle, SenderKind: m.AgentKind, SenderRemote: m.Remote, Source: "channel_mcp", Status: MessageDone, Text: body, TriggerID: r.Trigger, Hop: r.Hop, CreatedAt: now}
	if m.ID == "" {
		msg.SenderType = SenderUser
		msg.Source = "channel_file"
		if len(origin) > 0 && origin[0] != "" {
			msg.Source = origin[0]
		}
	}
	if file != nil {
		var last string
		query := "SELECT artifact,version,digest,message,source_only,source_node FROM channel_artifacts WHERE topic=? AND member=? AND name=? AND kind=?"
		args := []any{topic, m.ID, file.Name, file.Kind}
		if node := s.meshNode.Load(); node != 0 {
			// Each origin can publish independently while partitioned. Extend a
			// locally authored artifact branch only; a simultaneous upload from
			// another node keeps its own ID, version sequence and body.
			query += " AND (EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=cast(channel_artifacts.artifact AS TEXT) AND origin=? AND body IS NOT NULL) OR (?=1 AND NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=cast(channel_artifacts.artifact AS TEXT))))"
			args = append(args, node, node)
		}
		err = tx.QueryRow(query+" ORDER BY version DESC,message DESC LIMIT 1", args...).Scan(&file.ID, &file.Version, &last, &file.Message, &file.SourceOnly, &file.SourceNode)
		if err != nil && err != sql.ErrNoRows {
			return msg, err
		}
		if last == file.Digest {
			msg.ID = file.Message
			return msg, nil
		}
		file.Version++
	}
	res, err := tx.Exec(`INSERT INTO channel_messages(id,channel_id,topic_id,sender_type,sender_id,sender_name,sender_handle,sender_kind,sender_remote,source,text,status,hop,created_at,trigger_id)
 VALUES(`+s.messageIDExpr()+`,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ChannelID, topic, msg.SenderType, m.ID, m.Label(), m.Handle, m.AgentKind, m.Remote, msg.Source, body, msg.Status, r.Hop, now.UnixMilli(), r.Trigger)
	if err != nil {
		return msg, err
	}
	msg.ID, err = res.LastInsertId()
	if err != nil {
		return msg, err
	}
	r.ID = msg.ID
	if r.Root == 0 && len(r.Requests) > 0 {
		r.Root = msg.ID
		if r.Group == "" {
			r.Group = fmt.Sprint(msg.ID)
		}
	}
	r.Status = MessageDone
	r.Member = m.ID
	r.Author = m.Label()
	if file != nil {
		if file.ID == 0 {
			file.ID = msg.ID
		}
		file.Message = msg.ID
		var already int
		if r.PublicationTurn > 0 {
			if err = tx.QueryRow("SELECT coalesce(sum(length(a.body)),0) FROM channel_artifacts a JOIN channel_messages m ON a.message=m.id WHERE a.topic=? AND a.source_only=0 AND json_valid(m.work_json) AND json_extract(m.work_json,'$.PublicationTurn')=?", topic, r.PublicationTurn).Scan(&already); err != nil {
				return msg, err
			}
		}
		file.SourceOnly = len(data) > MaxReplicatedArtifact || already+len(data) > MaxReplicatedDeliverableTotal
		file.Size = len(data)
		if file.SourceOnly {
			file.SourceNode = int(s.meshNode.Load())
		}
		bodyData := data
		if file.SourceOnly {
			bodyData = []byte{}
		}
		_, err = tx.Exec(`INSERT INTO channel_artifacts(topic,message,artifact,version,member,author,name,kind,digest,mime,description,body,source_only,source_node,body_size) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, topic, msg.ID, file.ID, file.Version, m.ID, m.Label(), file.Name, file.Kind, file.Digest, file.Mime, file.Description, bodyData, file.SourceOnly, file.SourceNode, len(data))
		if err == nil && file.SourceOnly {
			_, err = tx.Exec("INSERT INTO channel_artifact_local(message,body) VALUES(?,?)", msg.ID, data)
		}
		if err != nil {
			return msg, err
		}
		body = fmt.Sprintf("E%d v%d · %s · %d B %s", file.ID, file.Version, file.Name, file.Size, file.Description)
		msg.Text = body
	}
	for i := range r.Notes {
		r.Notes[i].Source = msg.ID
	}
	r.Summary = brief(body, 180)
	raw, err := json.Marshal(r)
	if err != nil {
		return msg, err
	}
	if _, err = tx.Exec("UPDATE channel_messages SET text=?,work_json=? WHERE id=?", body, string(raw), msg.ID); err != nil {
		return msg, err
	}
	if _, err = tx.Exec("UPDATE channel_topics SET updated_at=? WHERE id=? AND channel_id=?", now.UnixMilli(), topic, m.ChannelID); err != nil {
		return msg, err
	}
	return msg, tx.Commit()
}

func artifactFor(m Member, c channelmcp.Call) (Artifact, error) {
	name := strings.TrimSpace(c.Args.Name)
	if name == "" {
		name = path.Base(c.Args.Path)
	}
	if strings.HasPrefix(name, ".") || name == "" || strings.ContainsAny(name, "/\\\r\n") || len(c.Data) > channelmcp.MaxFile {
		return Artifact{}, fmt.Errorf("invalid artifact name or size")
	}
	a := Artifact{Author: m.Label(), Name: name, Size: len(c.Data), Kind: "file", Description: c.Args.Text, Digest: channelmcp.Hash(c.Data), Mime: http.DetectContentType(c.Data)}
	if c.Args.Kind == htmlbundle.Kind {
		if c.Name == "change_publish" {
			return a, fmt.Errorf("HTML bundle cannot be a patch")
		}
		if err := htmlbundle.Validate(c.Data); err != nil {
			return a, err
		}
		a.Kind = htmlbundle.Kind
		a.Mime = htmlbundle.MIME
	}
	if c.Name == "change_publish" {
		if !utf8.Valid(c.Data) || !(bytes.Contains(c.Data, []byte("diff --git ")) || bytes.Contains(c.Data, []byte("--- ")) && bytes.Contains(c.Data, []byte("+++ "))) {
			return a, fmt.Errorf("expected a unified patch")
		}
		a.Kind = "patch"
	}
	return a, nil
}

// Trim common lines before and after a replacement. This produces a single
// review hunk without running commands or interpreting a patch.
func artifactDiff(old, next []byte) (string, error) {
	if !utf8.Valid(old) || !utf8.Valid(next) || len(old)+len(next) > 1<<20 {
		return "", fmt.Errorf("download both versions for binary or large files")
	}
	a, b := strings.Split(string(old), "\n"), strings.Split(string(next), "\n")
	first := 0
	for first < min(len(a), len(b)) && a[first] == b[first] {
		first++
	}
	i, j := len(a), len(b)
	for i > first && j > first && a[i-1] == b[j-1] {
		i--
		j--
	}
	var out strings.Builder
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", first+1, i-first, first+1, j-first)
	for _, line := range a[first:i] {
		fmt.Fprintln(&out, "-"+line)
	}
	for _, line := range b[first:j] {
		fmt.Fprintln(&out, "+"+line)
	}
	return out.String(), nil
}

// PublishFile shares a file explicitly selected in the local topic panel.
// It creates no assignment and does not change the current user request.
func (h *Hub) PublishFile(topic, name string, data []byte) error {
	return h.PublishInboundFile(topic, name, data, "")
}

// PublishInboundFile keeps the transport origin to prevent message echoes.
func (h *Hub) PublishInboundFile(topic, name string, data []byte, source string) error {
	top, err := h.store.GetTopic(topic)
	if err != nil {
		return err
	}
	ch, err := h.store.GetChannel(top.ChannelID)
	if err != nil {
		return err
	}
	if !ch.Collaboration.SharedFilesEnabled() {
		return ErrFilesOff
	}
	if top.Status == TopicResolved {
		return ErrTopicResolved
	}
	owner := Member{ChannelID: top.ChannelID, DisplayName: "你"}
	file, err := artifactFor(owner, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Name: name}, Data: data})
	if err != nil {
		return err
	}
	h.finishMu.Lock()
	_, err = h.store.postShared(topic, owner, WorkTurn{Action: "artifact_publish"}, "", &file, data, source)
	h.finishMu.Unlock()
	if err == nil {
		h.notify(top.ChannelID, topic)
	}
	return err
}
