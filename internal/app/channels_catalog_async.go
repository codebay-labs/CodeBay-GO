package app

import (
	"context"
	"encoding/json"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type channelCatalogSave struct {
	latest     agentCatalog
	sig, saved string
	running    bool
}

func (a *App) queueChannelCatalogSave(st *channelsState, remote, kind string, next agentCatalog) {
	if !next.Usable() {
		return
	}
	key := memberOptionsCacheKey(remote, kind)
	copy := next
	copy.At = 0
	raw, _ := json.Marshal(copy)
	sig := string(raw)
	if st.catalogSaves == nil {
		st.catalogSaves = map[string]*channelCatalogSave{}
	}
	state := st.catalogSaves[key]
	if state == nil {
		state = &channelCatalogSave{}
		st.catalogSaves[key] = state
	}
	if state.sig == sig && (state.running || state.saved == sig) {
		return
	}
	state.latest, state.sig = next, sig
	a.startChannelCatalogSave(st, remote, kind, key, state)
}
func (a *App) startChannelCatalogSave(st *channelsState, remote, kind, key string, state *channelCatalogSave) {
	if state.running {
		return
	}
	call := a.rpcFunc()
	if call == nil {
		return
	}
	state.running = true
	cat, sig := state.latest, state.sig
	go func() {
		var out agentopts.CatalogSaveResult
		ctx, cancel := context.WithTimeout(context.Background(), daemonCacheRPCTimeout)
		err := call(ctx, protocol.MethodAgentCatalogSave, agentopts.CatalogSaveParams{Remote: remote, AgentKind: kind, Catalog: cat}, &out)
		cancel()
		a.post(func() {
			if a.channels != st || st.catalogSaves[key] != state {
				return
			}
			state.running = false
			if err == nil {
				state.saved = sig
			}
			if state.sig != sig {
				a.startChannelCatalogSave(st, remote, kind, key, state)
				return
			}
			if st.memberOptions.key == key {
				if out.Catalog.Usable() {
					st.memberOptions.catalog = out.Catalog
				} else {
					st.memberOptions.catalog = cat
				}
				st.memberOptions.loaded = true
				a.notifyChannelsUI()
			}
		})
	}()
}
