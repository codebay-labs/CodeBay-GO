package app

import (
	"github.com/codebay-labs/codebay-go/internal/channels"
	"testing"
)

func TestBuiltinContextToggleWithoutMachineSettings(t *testing.T) {
	a, ch, remote, local := policyTestApp(t, nil)
	store := daemonFor(t, a).store
	a.settingsValues = nil
	for _, m := range []channels.Member{local, remote} {
		for _, enabled := range []bool{true, false} {
			a.channelSetMemberBillionContext(ch.ID, m, enabled)
			saved, err := store.GetMember(m.ID)
			if err != nil || saved.BillionContext != enabled {
				t.Fatalf("host %q: expected long context=%t, member=%+v err=%v", m.Remote, enabled, saved, err)
			}
		}
	}
}
