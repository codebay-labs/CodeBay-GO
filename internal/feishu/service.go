// Package feishu bridges daemon-owned CodeBay topics to Feishu threads.
package feishu

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
	_ "modernc.org/sqlite"
)

type options struct {
	Enabled, Auto, Approve, Ask, Reply, Files, All, Notify, Control, Free, SideQuestions bool
}
type binding struct {
	Private bool
	options
	Chat, Tenant, Owner, Admins, Editors string
	Since                                int64
}
type link struct {
	Channel, Root, Thread, Status, Epoch string
	Floor, Cursor, LastUser              int64
	Paused, Detached                     bool
	Override                             *options
	Sent                                 map[string]bool
	PendingFiles                         map[int64]bool
	OpenCards                            map[string]string
	public                               []publicSideRecord
}

func (l *link) effective(b *binding) options {
	if l != nil && l.Override != nil {
		return *l.Override
	}
	return b.options
}

type config struct {
	Pins        map[string]bool
	Personal    *binding
	DirectLinks map[string]*link
	Selections  map[string]selection
	App         string
	Enabled     bool
	Bindings    map[string]*binding
	Links       map[string]*link
}
type pairing struct {
	Private                            bool
	Issue                              string
	Channel, Code, Chat, Tenant, Owner string
	Until                              time.Time
}
type ticket struct {
	Topic, Member, Message, Operation, Epoch string
	Input                                    acpservice.PendingInput
	Version                                  int64
}

// InputService provides pending approval and elicitation heads and dispatches
// answers to local or remote channel sessions.
type InputService interface {
	PendingInputs(string) []acpservice.PendingInput
	Approve(context.Context, json.RawMessage) (any, error)
	Elicit(context.Context, json.RawMessage) (any, error)
}
type Service struct {
	side          *sidequery.Engine
	sideCards     map[string]sideRefresh
	sideRunning   int
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	db            *sql.DB
	store         *channels.Store
	hub           *channels.Hub
	agents        InputService
	changed       func(string, string)
	mu            sync.Mutex
	setupMu       sync.Mutex
	revision      uint64
	syncing       map[string]bool
	processing    map[string]bool
	menus         map[string]menu
	cfg           config
	accessRequest pairing
	pending       pairing
	qr            registration
	api           *api
	stop          context.CancelFunc
	connection    atomic.Value
	lastErr       string
	cards         map[string]ticket
	wake          chan struct{}
	dirty         sync.Map
	retries       map[string]retry
	allowed       atomic.Pointer[map[[3]string]bool]
}

func id() string { return rand.Text() }
func Open(path string, store *channels.Store, hub *channels.Hub, agents InputService, changed func(string, string)) (*Service, error) {
	file, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	file.Close()
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`CREATE TABLE IF NOT EXISTS settings(id integer primary key,data blob);
 CREATE TABLE IF NOT EXISTS inbox(id text primary key,app text,body blob,created integer);
 CREATE TABLE IF NOT EXISTS delivery(id text primary key, attempts integer default 0, next integer default 0, started integer default 0);
 CREATE TABLE IF NOT EXISTS audit(at integer,actor text,topic text,action text);
 DELETE FROM inbox WHERE created<unixepoch()-604800;
 DELETE FROM delivery WHERE id NOT IN (SELECT id FROM inbox);
 DELETE FROM audit WHERE at<unixepoch()-2592000;`)
	if e != nil {
		db.Close()
		return nil, e
	}
	s := &Service{db: db, store: store, hub: hub, changed: changed, cards: map[string]ticket{}, wake: make(chan struct{}, 1)}
	if agents != nil {
		s.agents = agents
	}
	s.cfg = config{Bindings: map[string]*binding{}, Links: map[string]*link{}}
	var b []byte
	if e = db.QueryRow("SELECT data FROM settings WHERE id=1").Scan(&b); e == nil {
		e = json.Unmarshal(b, &s.cfg)
	}
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		db.Close()
		return nil, e
	}
	s.initAccess()
	s.retries = map[string]retry{}
	s.syncing = map[string]bool{}
	s.processing = map[string]bool{}
	s.menus = map[string]menu{}
	for _, links := range []map[string]*link{s.cfg.Links, s.cfg.DirectLinks} {
		for _, l := range links {
			l.Status = ""
			// Old links have no reliable visibility boundary without a user message.
			if l.Floor == 0 && l.LastUser == 0 {
				l.Floor = l.Cursor
			}
		}
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.connection.Store("offline")
	s.refreshAllowed()
	s.wg.Add(1)
	go s.run()
	return s, nil
}
func (s *Service) Close() { s.cancel(); s.wg.Wait(); s.db.Close() }

// Publish a read-only index so unrelated group messages never enter the inbox.
func (s *Service) refreshAllowed() {
	index := map[[3]string]bool{}
	for _, b := range s.cfg.Bindings {
		if !b.Enabled {
			continue
		}
		for _, who := range strings.Fields(b.Owner + " " + b.Admins + " " + b.Editors) {
			index[[3]string{b.Tenant, b.Chat, who}] = true
		}
	}
	if b := s.cfg.Personal; b != nil {
		index[[3]string{b.Tenant, b.Chat, b.Owner}] = true
	}
	s.allowed.Store(&index)
}
func (s *Service) save() error {
	s.refreshAllowed()
	_, e := s.db.Exec("INSERT OR REPLACE INTO settings VALUES(1,?)", encode(s.cfg))
	if e != nil {
		s.lastErr = e.Error()
	}
	return e
}
func (s *Service) Notify(topic string) {
	if topic != "" {
		s.dirty.Store(topic, true)
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}
func (s *Service) connect() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
		s.cards = map[string]ticket{}
		for tid, l := range s.cfg.DirectLinks {
			l.Status = ""
			s.Notify(tid)
		}
		for tid, l := range s.cfg.Links {
			l.Status = ""
			s.Notify(tid)
		}
	}
	s.api = nil
	s.connection.Store("offline")
	if !s.cfg.Enabled {
		return
	}
	app := s.cfg.App
	s.mu.Unlock()
	secret, e := getSecret(app)
	s.mu.Lock()
	if e != nil || secret == "" {
		s.lastErr = fmt.Sprintf("credentials unavailable: %v", e)
		return
	}
	a := newAPI(s.cfg.App, secret)
	a.owner = s
	s.api = a
	ctx, cancel := context.WithCancel(s.ctx)
	s.stop = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for delay := time.Second; ctx.Err() == nil; delay = min(60*time.Second, delay*2) {
			s.connection.Store("connecting")
			err := listen(ctx, a.app, a.secret, func() {
				if ctx.Err() == nil {
					s.connection.Store("online")
				}
			}, func(data []byte) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return s.enqueue(a.app, data)
			})
			if ctx.Err() != nil {
				return
			}
			s.connection.Store(fmt.Sprintf("offline: %v", err))
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}()
}
func (s *Service) enqueue(app string, data []byte) error {
	var v envelope
	if json.Unmarshal(data, &v) != nil || v.Header.App != app || v.Header.ID == "" {
		return nil
	}
	key := v.Header.ID
	if v.Header.Kind == "im.message.receive_v1" {
		m, u := v.Event.Message, v.Event.Sender
		if u.Kind != "user" || m.Chat == "" || u.ID.Open == "" {
			return nil
		}
		if index := s.allowed.Load(); index != nil && !(*index)[[3]string{v.Header.Tenant, m.Chat, u.ID.Open}] && m.ChatType != "p2p" && len(m.Mentions) == 0 && !((m.Kind == "text" || m.Kind == "post") && strings.Contains(m.Content, "/bind")) {
			return nil
		}
		key = m.ID
	} else if v.Header.Kind != "card.action.trigger" {
		return nil
	}
	if key == "" {
		return nil
	}
	_, e := s.db.Exec("INSERT OR IGNORE INTO inbox VALUES(?,?,?,unixepoch())", app+":"+key, app, data)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return e
}
func (s *Service) run() {
	defer s.wg.Done()
	s.setupMu.Lock()
	s.mu.Lock()
	s.connect()
	s.mu.Unlock()
	s.setupMu.Unlock()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var next time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		}
		s.mu.Lock()
		if s.api != nil {
			if s.api.bot == "" {
				if e := s.api.identify(s.ctx); e != nil {
					s.lastErr = e.Error()
					s.mu.Unlock()
					continue
				}
			}
			s.processInbox(true)
			full := time.Now().After(next)
			if full {
				next = time.Now().Add(time.Minute)
			}
			s.syncTopics(full)
		} else {
			s.dirty.Clear()
		}
		s.mu.Unlock()
	}
}
func (s *Service) audit(who, topic, action string) {
	if _, e := s.db.Exec("INSERT INTO audit VALUES(unixepoch(),?,?,?)", who, topic, action); e != nil {
		s.lastErr = e.Error()
	}
}
