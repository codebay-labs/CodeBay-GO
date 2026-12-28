// Scoped to the managed 0.1.219 kernel. A signed Google parallel batch has
// one signed head. Use the kernel's existing whole-turn withdrawal rule
// whenever a fold would keep only some calls from that batch.
let target, adapter
export function initialize(url) {
  target = url
  adapter = new URL('bili-KKNVCWT4.js', url).href
}

// For a pre-existing partial fold, reconstruct only the affected batch from
// this request. Never look up content in a different request or session.
export function restoreGoogleBatch(original, visible, blocks) {
  const covered = new Set()
  for (const block of blocks) {
    if (block.active) for (const id of block.effectiveMessageIds ?? []) covered.add(id)
  }
  if (!covered.size) return visible
  const present = new Set(visible.map(m => m.id))
  const insert = new Map()
  const ref = (m, kind) => m?.contentType === kind && m.toolCallId && m.rawGoogleParts?.length
  for (let i = 0; i < original.length; i++) {
    const head = original[i]
    if (!ref(head, 'tool-call') || !head.rawGoogleParts[0].thoughtSignature ||
        !covered.has(head.id) || present.has(head.id) || !Number.isInteger(head.wireIndex)) continue
    const calls = [head]
    let j = i + 1
    while (ref(original[j], 'tool-call') && original[j].wireIndex === head.wireIndex) {
      calls.push(original[j++])
    }
    if (calls.length < 2 || calls.some(m => m.toolName === 'compress')) continue
    const first = calls.findIndex(m => present.has(m.id))
    if (first < 1 || calls[first].rawGoogleParts[0].thoughtSignature) continue
    const results = original.slice(j, j + calls.length)
    if (results.length !== calls.length || results.some(m => !ref(m, 'tool-result'))) continue
    // Restore only an unambiguous missing prefix. Preserve already-visible
    // results (including redactions) and never duplicate a call or result.
    if (calls.some((m, k) => results[k].toolCallId !== m.toolCallId ||
        (k < first
          ? !covered.has(m.id) || !covered.has(results[k].id) || present.has(results[k].id)
          : !present.has(m.id) || !present.has(results[k].id)))) continue
    insert.set(calls[first].id, calls.slice(0, first))
    insert.set(results[first].id, results.slice(0, first))
    i = j + results.length - 1
  }
  if (!insert.size) return visible
  return visible.flatMap(m => insert.has(m.id) ? [...insert.get(m.id), m] : [m])
}

export async function load(url, context, nextLoad) {
  const result = await nextLoad(url, context)
  if ((url !== target && url !== adapter) || result.format !== 'module') return result
  const source = Buffer.from(result.source).toString('utf8')
  if (url === adapter) {
    const requestMarker = 'processedMessages=stripKernelSummaries(turn.messages,turn.state);'
    const loopMarker = 'const records=current.filter(m=>typeof m.id==="string"&&m.id.startsWith("acp_loop_"));const outBase=[...stripKernelSummaries(viewed,turn.state),...records];const out=outBase;'
    const requestIndex = source.indexOf(requestMarker)
    const loopIndex = source.indexOf(loopMarker)
    if (requestIndex < 0 || source.lastIndexOf(requestMarker) !== requestIndex ||
        loopIndex < 0 || source.lastIndexOf(loopMarker) !== loopIndex) {
      process.emitWarning('Unrecognized billion-context Google adapter boundary. Compatibility patch skipped.')
      return result
    }
    const requestApply = 'processedMessages=stripKernelSummaries(turn.messages,turn.state);processedMessages=restoreGoogleBatch(msgs,processedMessages,turn.state.blocks);'
    const loopApply = 'const records=current.filter(m=>typeof m.id==="string"&&m.id.startsWith("acp_loop_"));const outBase=[...stripKernelSummaries(viewed,turn.state),...records];const out=prepared.protocol===\'google\'?restoreGoogleBatch(prepared.originalMessages,outBase,turn.state.blocks):outBase;'
    const patches = [[requestIndex, requestMarker, requestApply], [loopIndex, loopMarker, loopApply]]
      .sort((a, b) => b[0] - a[0])
    let patched = source
    for (const [index, marker, replacement] of patches) {
      patched = patched.slice(0, index) + replacement + patched.slice(index + marker.length)
    }
    return {...result, source: patched + '\n' + restoreGoogleBatch.toString()}
  }
  const marker = 'return{reasoningIds,callIds,callMessages,callIdByMessageId,resultIdByCallId,groups:computeTurnGroups(messages)}'
  const start = source.indexOf('function buildIntegrityPre(messages){')
  const index = source.indexOf(marker, start)
  if (start < 0 || index < start || index > start + 2048 || index !== source.lastIndexOf(marker)) {
    process.emitWarning('Unrecognized billion-context Google fold boundary. Compatibility patch skipped.')
    return result
  }
  const replacement = `
    const groups = computeTurnGroups(messages)
    const signed = new Set()
    for (const call of callMessages) {
      if (call.googleThoughtSignature || call.rawGoogleParts?.[0]?.thoughtSignature) signed.add(call.id)
    }
    if (signed.size) {
      for (const group of groups) {
        if (!group.some(id => signed.has(id))) continue
        const calls = group.filter(id => callIds.has(id))
        if (calls.length > 1) for (const id of calls) reasoningIds.add(id)
      }
    }
    return {reasoningIds,callIds,callMessages,callIdByMessageId,resultIdByCallId,groups}
  `
  return {...result, source: source.slice(0, index) + replacement + source.slice(index + marker.length)}
}
