package channels

import "strings"

// Stage projections group all matching evidence before applying pagination.
const deliveryRawCTE = `WITH RECURSIVE scope_args AS (SELECT ? channel,? topic1,? topic2), all_results AS MATERIALIZED (
 SELECT d.id,d.channel_id,d.topic_id,d.created_at,d.payload FROM channel_deliverables d,scope_args sc WHERE d.channel_id=sc.channel AND (sc.topic1='' OR d.topic_id=sc.topic2)
 UNION ALL SELECT 'artifact:'||a.message,m.channel_id,a.topic,m.created_at,
 json_object('id','artifact:'||a.message,'channel_id',m.channel_id,'topic_id',a.topic,'message_id',a.message,
 'member_id',a.member,'author',a.author,'node','','workdir','','kind','artifact','title',a.name,'summary',a.description,
 'status','published','created_at',m.created_at,'version',a.version,'changes',json('[]'),'tests',json('[]'),'source_node',a.source_node,
 'artifacts',json_array(json_object('message_id',a.message,'id',a.artifact,'version',a.version,'name',a.name,'mime',a.mime,'size',CASE WHEN a.source_only!=0 THEN a.body_size ELSE length(a.body) END,'digest',a.digest,'source_only',json(CASE WHEN a.source_only!=0 THEN 'true' ELSE 'false' END),'source_node',a.source_node)),
 'coverage','artifact_only','result_ids',json('[]')) FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message,scope_args sc
 WHERE m.channel_id=sc.channel AND (sc.topic1='' OR a.topic=sc.topic2) AND (a.message=(SELECT requested FROM filter_args) OR NOT EXISTS(SELECT 1 FROM channel_deliverables d JOIN json_each(d.payload,'$.artifacts') j ON json_extract(j.value,'$.id')=a.artifact AND json_extract(j.value,'$.version')=a.version WHERE d.topic_id=a.topic AND json_extract(d.payload,'$.kind')!='milestone'))
 )`

const deliveryReplyUnion = `
 UNION ALL SELECT 'reply:'||m.id,m.channel_id,m.topic_id,m.created_at,
 json_object('id','reply:'||m.id,'channel_id',m.channel_id,'topic_id',m.topic_id,'message_id',m.id,'member_id',m.sender_id,'author',m.sender_name,'host',m.sender_remote,'agent_kind',m.sender_kind,'kind',CASE WHEN json_valid(m.work_json) AND coalesce(json_extract(m.work_json,'$.Action'),'')!='' AND json_extract(m.work_json,'$.Action')!='channel_reply' THEN 'task_event' ELSE 'reply' END,'title',CASE WHEN json_valid(m.work_json) THEN coalesce(nullif(json_extract(m.work_json,'$.Task'),''),'Historical reply') ELSE 'Historical reply' END,'summary',CASE WHEN json_valid(m.work_json) THEN coalesce(nullif(json_extract(m.work_json,'$.Summary'),''),substr(m.text,1,500)) ELSE substr(m.text,1,500) END,'status',m.status,'created_at',m.created_at,'version',1,'coverage','reply_only','changes',json('[]'),'artifacts',json('[]'),'tests',json('[]'),'result_ids',json('[]'))
 FROM channel_messages m,scope_args sc WHERE m.channel_id=sc.channel AND (sc.topic1='' OR m.topic_id=sc.topic2) AND m.sender_type='member' AND m.status IN ('streaming','done','error','cancelled','archived') AND (m.trigger_id>0 OR CASE WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Root'),0)>0 ELSE 0 END) AND (NOT json_valid(m.work_json) OR coalesce(json_extract(m.work_json,'$.Action'),'') NOT LIKE 'workspace_%')
 AND NOT EXISTS(SELECT 1 FROM channel_deliverables d WHERE d.topic_id=m.topic_id AND d.message_id=m.id AND json_extract(d.payload,'$.kind')='turn') AND NOT EXISTS(SELECT 1 FROM channel_artifacts a WHERE a.message=m.id)
`

const deliveryScopeCTE = `,
 scoped0 AS MATERIALIZED (
 SELECT r.*,json_extract(r.payload,'$.kind') kind,
 CASE WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Root'),0) ELSE 0 END work_root,
 coalesce(m.trigger_id,0) trigger_id,coalesce(m.status,'') message_status,
 CASE WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Replaces'),0) ELSE 0 END replaces,
 coalesce(json_extract(r.payload,'$.request_message_id'),0) stored_root
 FROM all_results r LEFT JOIN channel_messages m ON m.id=json_extract(r.payload,'$.message_id') AND m.channel_id=r.channel_id AND m.topic_id=r.topic_id
 ), legacy_walk(origin,channel_id,topic_id,node,depth) AS (
 SELECT id,channel_id,topic_id,CASE WHEN work_root>0 THEN work_root ELSE trigger_id END,0 FROM scoped0 WHERE stored_root=0 AND kind!='milestone' AND (work_root>0 OR trigger_id>0)
 UNION ALL SELECT w.origin,w.channel_id,w.topic_id,CASE WHEN json_valid(m.work_json) AND coalesce(json_extract(m.work_json,'$.Root'),0)>0 AND json_extract(m.work_json,'$.Root')!=m.id THEN json_extract(m.work_json,'$.Root') ELSE m.trigger_id END,w.depth+1 FROM legacy_walk w JOIN channel_messages m ON m.id=w.node AND m.channel_id=w.channel_id AND m.topic_id=w.topic_id WHERE m.sender_type='member' AND w.depth<63 AND m.trigger_id!=m.id
 ), legacy_roots AS MATERIALIZED (SELECT w.origin,min(w.node) request_id FROM legacy_walk w JOIN channel_messages m ON m.id=w.node AND m.channel_id=w.channel_id AND m.topic_id=w.topic_id WHERE m.sender_type IN ('user','external') AND NOT EXISTS(SELECT 1 FROM channel_artifacts ar WHERE ar.message=m.id) AND (NOT json_valid(m.work_json) OR coalesce(json_extract(m.work_json,'$.Action'),'')!='artifact_publish') GROUP BY w.origin), linked AS MATERIALIZED (
 SELECT r.*,CASE WHEN r.kind='milestone' THEN 0 WHEN r.stored_root>0 AND (root.id IS NULL OR root.channel_id=r.channel_id AND root.topic_id=r.topic_id AND root.sender_type IN ('user','external') AND NOT EXISTS(SELECT 1 FROM channel_artifacts ar WHERE ar.message=root.id) AND (NOT json_valid(root.work_json) OR coalesce(json_extract(root.work_json,'$.Action'),'')!='artifact_publish')) THEN r.stored_root WHEN legacy.request_id>0 THEN legacy.request_id ELSE 0 END request_id,
 coalesce(root.created_at,nullif(json_extract(r.payload,'$.request_created_at'),0),r.created_at) request_time,
 coalesce(nullif(json_extract(r.payload,'$.request_title'),''),substr(root.text,1,2000),'User request') request_title
 FROM scoped0 r LEFT JOIN legacy_roots legacy ON legacy.origin=r.id LEFT JOIN channel_messages root ON root.id=CASE WHEN r.stored_root>0 THEN r.stored_root ELSE legacy.request_id END
 ), scoped AS MATERIALIZED (
 SELECT *,CASE WHEN request_id>0 THEN 'stage:'||topic_id||':'||request_id ELSE '' END stage_id,
 CASE WHEN message_status IN ('streaming','done','error','cancelled') THEN message_status ELSE json_extract(payload,'$.status') END actual_status
 FROM linked
 ), evidence AS MATERIALIZED (
 SELECT *,json_set(payload,'$.stage_id',stage_id,'$.request_message_id',request_id) projected FROM scoped WHERE kind!='stage'
 )`

const deliveryAggregateCTE = `,
 stage_keys AS MATERIALIZED (SELECT channel_id,topic_id,request_id,stage_id,min(request_time) request_time,coalesce(max(CASE WHEN kind='stage' THEN request_title END),max(CASE WHEN stored_root>0 THEN request_title END),max(request_title)) request_title FROM scoped WHERE request_id>0 GROUP BY channel_id,topic_id,request_id,stage_id),
 stage_page AS MATERIALIZED (SELECT * FROM stage_keys g,filter_args WHERE (requested=0 OR g.request_id=requested) AND (cursor=0 OR g.request_time<cursor OR (g.request_time=cursor AND g.stage_id<cursor_id)) ORDER BY g.request_time DESC,g.stage_id DESC LIMIT (SELECT page_limit FROM filter_args)),
 replacement_edges AS MATERIALIZED (
 SELECT DISTINCT e.stage_id,e.channel_id,e.topic_id,CAST(json_extract(e.payload,'$.message_id') AS INTEGER) message_id,e.replaces,e.actual_status
 FROM evidence e JOIN stage_page g ON g.stage_id=e.stage_id AND g.channel_id=e.channel_id AND g.topic_id=e.topic_id
 WHERE e.kind IN ('turn','reply') AND e.replaces>0 AND e.replaces!=json_extract(e.payload,'$.message_id')
 ), recovery_walk(stage_id,channel_id,topic_id,failed_id,visited,depth) AS (
 SELECT stage_id,channel_id,topic_id,replaces,printf(',%d,%d,',message_id,replaces),1 FROM replacement_edges WHERE actual_status='done'
 UNION ALL
 SELECT w.stage_id,w.channel_id,w.topic_id,e.replaces,w.visited||printf('%d,',e.replaces),w.depth+1
 FROM recovery_walk w JOIN replacement_edges e ON e.stage_id=w.stage_id AND e.channel_id=w.channel_id AND e.topic_id=w.topic_id AND e.message_id=w.failed_id
 WHERE e.actual_status='error' AND w.depth<64 AND instr(w.visited,printf(',%d,',e.replaces))=0
 ), recovered AS MATERIALIZED (SELECT DISTINCT stage_id,channel_id,topic_id,failed_id FROM recovery_walk),
 stages AS (
 SELECT g.stage_id id,g.channel_id,g.topic_id,g.request_time created_at,g.request_id message_id,
 json_object('id',g.stage_id,'stage_id',g.stage_id,'channel_id',g.channel_id,'topic_id',g.topic_id,'message_id',g.request_id,'request_message_id',g.request_id,'request_created_at',g.request_time,'request_title',g.request_title,'kind','stage','title',g.request_title,'summary',coalesce((SELECT json_extract(e.payload,'$.summary') FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind IN ('turn','reply') AND e.actual_status='done' AND coalesce(json_extract(e.payload,'$.summary'),'')!='' ORDER BY e.created_at DESC,e.id DESC LIMIT 1),''),'created_at',g.request_time,'version',1,
 'status',CASE WHEN EXISTS(SELECT 1 FROM scoped e WHERE e.stage_id=g.stage_id AND (e.kind='stage' AND json_extract(e.payload,'$.status')='streaming' OR e.kind!='stage' AND e.actual_status='streaming')) THEN 'streaming'
 WHEN EXISTS(SELECT 1 FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind IN ('turn','reply') AND e.actual_status='error' AND NOT EXISTS(SELECT 1 FROM recovered successor WHERE successor.stage_id=e.stage_id AND successor.channel_id=e.channel_id AND successor.topic_id=e.topic_id AND successor.failed_id=json_extract(e.payload,'$.message_id'))) THEN 'error'
 WHEN EXISTS(SELECT 1 FROM scoped e WHERE e.stage_id=g.stage_id AND (e.kind='stage' AND json_extract(e.payload,'$.status')='cancelled' OR e.kind!='stage' AND e.actual_status='cancelled')) THEN 'cancelled'
 WHEN EXISTS(SELECT 1 FROM scoped e WHERE e.stage_id=g.stage_id AND e.kind='stage' AND json_extract(e.payload,'$.status')='error') THEN 'error' ELSE 'done' END,
 'turn_count',(SELECT count(*) FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind IN ('turn','reply')),
 'audit_count',(SELECT count(*) FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind='turn'),
 'reply_count',(SELECT count(DISTINCT json_extract(e.payload,'$.message_id')) FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind IN ('turn','reply')),
 'task_status',coalesce((SELECT json_extract(e.payload,'$.task_status') FROM scoped e WHERE e.stage_id=g.stage_id AND e.kind='stage'),'pending'),
 'runtime_members',json(coalesce((SELECT json_extract(e.payload,'$.runtime_members') FROM scoped e WHERE e.stage_id=g.stage_id AND e.kind='stage' AND json_extract(e.payload,'$.status')='streaming'),'[]')),
 'file_count',(SELECT count(DISTINCT json_array(coalesce(json_extract(e.payload,'$.source_node'),0),json_extract(e.payload,'$.host'),json_extract(e.payload,'$.workdir'),json_extract(j.value,'$.path'))) FROM evidence e,json_each(e.payload,'$.changes') j WHERE e.stage_id=g.stage_id),
 'artifact_count',(SELECT count(DISTINCT json_array(json_extract(j.value,'$.id'),json_extract(j.value,'$.version'))) FROM evidence e,json_each(e.payload,'$.artifacts') j WHERE e.stage_id=g.stage_id),
 'test_count',(SELECT count(*) FROM evidence e,json_each(e.payload,'$.tests') j WHERE e.stage_id=g.stage_id),
 'contributors',json(coalesce((SELECT json_group_array(author) FROM (SELECT DISTINCT json_extract(e.payload,'$.author') author FROM evidence e WHERE e.stage_id=g.stage_id AND coalesce(json_extract(e.payload,'$.author'),'')!='' ORDER BY author LIMIT 64)),'[]')),
 'hosts',json(coalesce((SELECT json_group_array(host) FROM (SELECT DISTINCT coalesce(nullif(json_extract(e.payload,'$.host'),''),'local')||CASE WHEN coalesce(json_extract(e.payload,'$.source_node'),0)>0 THEN ' @ node-'||json_extract(e.payload,'$.source_node') ELSE '' END host FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind IN ('turn','reply') ORDER BY host LIMIT 64)),'[]')),
 'result_ids',json(coalesce((SELECT json_group_array(id) FROM (SELECT e.id FROM evidence e WHERE e.stage_id=g.stage_id ORDER BY e.created_at,e.id LIMIT 100)),'[]')),
 'changes',json('[]'),'artifacts',json(coalesce((SELECT json_group_array(json(ref)) FROM (
 SELECT min(json_set(j.value,'$.message_id',coalesce(nullif(json_extract(j.value,'$.message_id'),0),a.message,CASE WHEN e.kind='artifact' THEN json_extract(e.payload,'$.message_id') ELSE 0 END))) ref
 FROM evidence e JOIN json_each(e.payload,'$.artifacts') j LEFT JOIN channel_artifacts a ON a.topic=e.topic_id AND a.artifact=json_extract(j.value,'$.id') AND a.version=json_extract(j.value,'$.version')
 WHERE e.stage_id=g.stage_id GROUP BY json_extract(j.value,'$.id'),json_extract(j.value,'$.version') ORDER BY max(coalesce(a.message,json_extract(e.payload,'$.message_id'))) DESC LIMIT 8
 )),'[]')),'tests',json('[]'),'coverage',CASE WHEN EXISTS(SELECT 1 FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind='turn') THEN 'stage_aggregate' WHEN EXISTS(SELECT 1 FROM evidence e WHERE e.stage_id=g.stage_id AND e.kind='reply') THEN 'historical_reply_only' ELSE 'no_audit' END,
 'sync_state',CASE WHEN EXISTS(SELECT 1 FROM scoped e WHERE e.stage_id=g.stage_id AND (e.actual_status='streaming' OR json_extract(e.payload,'$.status')='streaming')) THEN 'partial'
 WHEN EXISTS(SELECT 1 FROM evidence e,json_each(e.payload,'$.changes') c,json_each(json_array(json_extract(c.value,'$.before_blob'),json_extract(c.value,'$.after_blob'),json_extract(c.value,'$.patch_blob'))) h WHERE e.stage_id=g.stage_id AND h.value!='' AND NOT (h.key=0 AND coalesce(json_extract(c.value,'$.before_source_only'),0) OR h.key=1 AND coalesce(json_extract(c.value,'$.after_source_only'),0) OR h.key=2 AND coalesce(json_extract(c.value,'$.patch_source_only'),0)) AND NOT EXISTS(SELECT 1 FROM channel_deliverable_integrity i WHERE i.topic_id=e.topic_id AND i.hash=h.value)) THEN 'partial'
 WHEN EXISTS(SELECT 1 FROM evidence e,json_each(e.payload,'$.artifacts') a WHERE e.stage_id=g.stage_id AND NOT coalesce(json_extract(a.value,'$.source_only'),0) AND NOT EXISTS(SELECT 1 FROM channel_artifacts x WHERE x.topic=e.topic_id AND x.artifact=json_extract(a.value,'$.id') AND x.version=json_extract(a.value,'$.version') AND x.digest=json_extract(a.value,'$.digest') AND length(x.body)=json_extract(a.value,'$.size'))) THEN 'partial'
 WHEN EXISTS(SELECT 1 FROM evidence e,json_each(e.payload,'$.changes') c WHERE e.stage_id=g.stage_id AND (json_extract(c.value,'$.before_source_only') OR json_extract(c.value,'$.after_source_only') OR json_extract(c.value,'$.patch_source_only'))) OR EXISTS(SELECT 1 FROM evidence e,json_each(e.payload,'$.artifacts') a WHERE e.stage_id=g.stage_id AND json_extract(a.value,'$.source_only')) THEN 'source_only' ELSE 'available' END) payload
 FROM stage_page g
 ), projected AS (
 SELECT id,created_at,message_id,'' filter_stage,payload FROM stages
 UNION ALL SELECT id,created_at,json_extract(payload,'$.message_id'),stage_id,projected FROM evidence WHERE request_id=0 OR json_extract(payload,'$.message_id')=(SELECT requested FROM filter_args)
 )`

func deliveryStageQuery(view, stageID string, messageID int64) string {
	// Parameters preserve the stable (created_at,id) cursor across stage and raw views.
	raw := deliveryRawCTE
	if view != "turns" || stageID != "" {
		raw = strings.TrimSuffix(raw, " )") + deliveryReplyUnion + " )"
	}
	q := raw + deliveryScopeCTE + `, filter_args AS (SELECT ? stage1,? stage2,? requested,? requested2,? cursor,? cursor_lt,? cursor_eq,? cursor_id,? page_limit)`
	if view == "turns" || stageID != "" {
		q += `, projected AS (SELECT e.id,e.created_at,json_extract(e.payload,'$.message_id') message_id,e.stage_id filter_stage,e.projected payload FROM evidence e)`
	} else {
		q += deliveryAggregateCTE
	}
	return q + ` SELECT payload FROM projected,filter_args WHERE (stage1='' OR filter_stage=stage2) AND (requested=0 OR message_id=requested2) AND (cursor=0 OR created_at<cursor_lt OR (created_at=cursor_eq AND id<cursor_id)) ORDER BY created_at DESC,id DESC LIMIT (SELECT page_limit FROM filter_args)`
}
