package channels

import (
	"database/sql"
	"fmt"
)

func (m *MeshStore) installJoinGuards(tx *sql.Tx) error {
	for _, table := range meshTables {
		if table == "mesh_projects" {
			continue
		}
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			name := "mesh_join_guard_" + table + "_" + op
			q := fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s; CREATE TRIGGER %[1]s BEFORE %[2]s ON %[3]s
 WHEN (SELECT applying FROM mesh_identity)=0 AND EXISTS(SELECT 1 FROM mesh_join_state WHERE state IN ('pending','fallback','receiving'))
 BEGIN SELECT RAISE(ABORT,'mesh initial sync pending'); END;`, name, op, table)
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
	}
	return nil
}

// ArmBootstrap is called only by network activation, not ordinary standalone
// Store use. Existing upgraded databases and nodes with their own collaboration
// log are never marked pending or overwritten.
func (m *MeshStore) ArmBootstrap() error {
	_, err := m.store.db.Exec(`UPDATE mesh_join_state SET state=CASE WHEN NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity!='mesh_projects') AND NOT EXISTS(SELECT 1 FROM mesh_cursor WHERE position>0) THEN 'pending' ELSE 'ready' END WHERE state='candidate'`)
	if err != nil {
		return err
	}
	_, err = m.store.db.Exec("UPDATE mesh_join_state SET state='fallback' WHERE state='receiving'")
	return err
}
func (m *MeshStore) Ready() (bool, error) {
	var ready bool
	err := m.store.db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM mesh_join_state WHERE state IN ('pending','fallback','receiving'))").Scan(&ready)
	return ready, err
}

// DeclineBootstrap records a timed-out attempt without making the node ready.
func (m *MeshStore) DeclineBootstrap() error {
	_, err := m.store.db.Exec("UPDATE mesh_join_state SET state='fallback' WHERE state IN ('pending','receiving')")
	return err
}
func (m *MeshStore) StartSnapshotTransfer() error {
	res, err := m.store.db.Exec("UPDATE mesh_join_state SET state='receiving' WHERE state='pending'")
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrMeshBootstrapUnavailable
	}
	return nil
}
func (m *MeshStore) AllowBootstrap() (bool, error) {
	var allowed bool
	err := m.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_join_state WHERE state='pending')").Scan(&allowed)
	return allowed, err
}
func (m *MeshStore) MarkReady(progress map[int]int64) (bool, error) {
	tx, err := m.store.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for origin, seq := range progress {
		var current int64
		if err = tx.QueryRow("SELECT coalesce((SELECT seq FROM mesh_frontier WHERE origin=?),0)", origin).Scan(&current); err != nil {
			return false, err
		}
		if current < seq {
			return false, nil
		}
	}
	result, err := tx.Exec("UPDATE mesh_join_state SET state='ready' WHERE state IN ('pending','fallback','receiving')")
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, tx.Commit()
}
func (m *MeshStore) DecoratePage(p *MeshPage) error {
	var err error
	p.Progress, err = m.Progress()
	if err != nil {
		return err
	}
	p.Ready, err = m.Ready()
	if err != nil {
		return err
	}
	p.HistoryCutoff, err = m.HistoryCutoff()
	if err != nil {
		return err
	}
	has, err := m.HasReceipts()
	if err != nil {
		return err
	}
	p.HistoryComplete = !has
	p.ReceiptVersion = MeshReceiptVersion
	return nil
}
