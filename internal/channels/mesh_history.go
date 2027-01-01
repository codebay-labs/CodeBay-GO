package channels

import (
	"database/sql"
	"fmt"
	"strings"
)

// Retain recent timeline content and explicit metadata dependencies. Other
// tables contain current workspace configuration or knowledge, not a chat log.
func meshSeedFilter(table string) string {
	switch table {
	case "channel_messages":
		return "WHERE id IN (SELECT id FROM mesh_seed_keep)"
	case "channel_artifacts":
		return "WHERE message IN (SELECT id FROM mesh_seed_keep)"
	case "channel_topic_archives":
		return "WHERE created_at>=?"
	default:
		return ""
	}
}

// Keep the trigger chain, published artifact roots and work references of
// included messages, irrespective of age. UNION makes cycles harmless.
// The recursive branches only inspect rows reached by a retained reference.
var meshWorkReferences = []string{"Root", "Trigger", "Reference", "PatchID", "Replaces", "RepeatOf"}

func meshWorkReference(row, key string) string {
	return "CASE WHEN json_valid(" + row + ".work_json) THEN CAST(json_extract(" + row + ".work_json,'$." + key + "') AS INTEGER) ELSE 0 END"
}

func meshMessageClosure(roots string) string {
	q := "WITH RECURSIVE wanted(id) AS (" + roots + `
 UNION SELECT m.trigger_id FROM channel_messages m JOIN wanted w ON m.id=w.id WHERE m.trigger_id>0
 UNION SELECT a.artifact FROM channel_artifacts a JOIN wanted w ON a.message=w.id WHERE a.artifact>0`
	for _, key := range meshWorkReferences {
		value := meshWorkReference("m", key)
		q += " UNION SELECT " + value + " FROM channel_messages m JOIN wanted w ON m.id=w.id WHERE " + value + ">0"
	}
	return q + ") SELECT id FROM wanted WHERE id>0"
}

// journalDependencies records previously excluded local rows before a new
// mutation references them. Nothing is deleted locally; we only materialize
// the specific old dependency on replicas. The enclosing SQLite trigger and
// its sequence allocation form one atomic business transaction.
func (m *MeshStore) journalDependencies(roots string) string {
	closure := meshMessageClosure(roots)
	var out strings.Builder
	for _, name := range []string{"channel_messages", "channel_artifacts"} {
		t := m.tables[name]
		cols := make([]string, len(t.columns))
		for i, col := range t.columns {
			cols[i] = "r." + col
			if name == "channel_artifacts" && col == "body" {
				cols[i] = "hex(" + cols[i] + ")"
			}
		}
		fmt.Fprintf(&out, `INSERT INTO mesh_log(origin,seq,clock,entity,ref,body)
 SELECT node,seq+n,clock+n,'%[1]s',ref,payload FROM mesh_identity CROSS JOIN
 (SELECT row_number() OVER (ORDER BY r.%[2]s) n,cast(r.%[2]s AS TEXT) ref,json_array(%[3]s) payload
 FROM %[1]s r WHERE r.%[2]s IN (%[4]s) AND NOT EXISTS(
 SELECT 1 FROM mesh_log WHERE entity='%[1]s' AND ref=cast(r.%[2]s AS TEXT))) ORDER BY n;
 UPDATE mesh_identity SET seq=seq+changes(),clock=clock+changes();`, name, t.key, strings.Join(cols, ","), closure)
	}
	return out.String()
}

func (m *MeshStore) installHistoryDependencies(tx *sql.Tx) error {
	// Existing remote rows already have a journal entry. The guards ensure
	// ordinary turns do not scan history and replay never generates new events.
	for _, spec := range []struct{ table, op, root string }{
		{"channel_topics", "INSERT", "NEW.parent_msg_id"},
		{"channel_topics", "UPDATE", "NEW.parent_msg_id"},
		{"channel_knowledge", "INSERT", "NEW.source_msg_id"},
		{"channel_knowledge", "UPDATE", "NEW.source_msg_id"},
		{"channel_messages", "INSERT", "NEW.trigger_id"},
		{"channel_artifacts", "INSERT", "NEW.artifact"},
		{"channel_messages", "UPDATE", "OLD.id"},
	} {
		name := "mesh_history_dependency_" + spec.table + "_" + spec.op
		var extra string
		if spec.op == "UPDATE" && spec.table == "channel_messages" {
			var checks []string
			for _, col := range m.tables[spec.table].columns {
				checks = append(checks, "NEW."+col+" IS NOT OLD."+col)
			}
			extra = " AND (NEW.status!='streaming' OR OLD.status!='streaming') AND (" + strings.Join(checks, " OR ") + ")"
		}
		q := fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s; CREATE TRIGGER %[1]s BEFORE %[2]s ON %[3]s
 WHEN (SELECT applying FROM mesh_identity)=0 AND %[4]s>0 AND NOT EXISTS(
 SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=cast(%[4]s AS TEXT)) %[6]s BEGIN
 %[5]s END;`, name, spec.op, spec.table, spec.root, m.journalDependencies("SELECT "+spec.root), extra)
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	// A terminal WorkTurn can refer to older shared artifacts, decisions or
	// failures. Activate those roots before the terminal journal entry, even
	// when the turn originally wrote work_json while still streaming.
	var refs []string
	for _, key := range meshWorkReferences {
		refs = append(refs, "SELECT "+meshWorkReference("NEW", key)+" AS id")
	}
	roots := strings.Join(refs, " UNION ")
	for _, op := range []string{"INSERT", "UPDATE"} {
		name := "mesh_history_work_" + op
		extra := ""
		if op == "UPDATE" {
			extra = " AND (NEW.status!='streaming' OR OLD.status!='streaming') AND (NEW.work_json IS NOT OLD.work_json OR NEW.status IS NOT OLD.status)"
		}
		q := fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s; CREATE TRIGGER %[1]s BEFORE %[2]s ON channel_messages
 WHEN (SELECT applying FROM mesh_identity)=0 AND EXISTS(SELECT 1 FROM (%[3]s) deps WHERE deps.id>0
 AND NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=cast(deps.id AS TEXT))) %[5]s BEGIN
 %[4]s END;`, name, op, roots, m.journalDependencies(roots), extra)
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}

	// A newly persisted result may pin a previously excluded historical turn or
	// artifact; put its source rows in the same transaction before the manifest.
	for _, op := range []string{"INSERT", "UPDATE"} {
		name := "mesh_history_deliverables_" + op
		roots := "SELECT NEW.message_id AS id UNION SELECT CAST(json_extract(value,'$.message_id') AS INTEGER) FROM json_each(NEW.payload,'$.artifacts')"
		q := fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s; CREATE TRIGGER %[1]s BEFORE %[2]s ON channel_deliverables
  WHEN (SELECT applying FROM mesh_identity)=0 AND EXISTS(SELECT 1 FROM (%[3]s) WHERE id>0 AND NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=cast(id AS TEXT))) BEGIN %[4]s END;`, name, op, roots, m.journalDependencies(roots))
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return nil
}
