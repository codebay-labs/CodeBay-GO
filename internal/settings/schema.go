package settings

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// swiftDateLayout is what Foundation's .iso8601 strategy writes: UTC, whole
// seconds, Z.
const swiftDateLayout = "2006-01-02T15:04:05Z"

// kind is the JSON shape a known key may hold.
type kind uint8

const (
	kindBool kind = iota + 1
	kindString
	kindNumber
	kindInteger
	kindDate
	kindArray
	kindObject
)

// field describes one known key: its shape, the Swift default to fill in when
// absent, and the shape below it.
type field struct {
	kind   kind
	def    any
	fields map[string]*field
	elem   *field
	// pairs marks an array of alternating name and object, which is how Swift
	// encodes a dictionary keyed by a struct, such as [AgentKind: AgentSettings].
	pairs bool
	// legacy names an older spelling of this key. A file carrying it is left
	// alone: filling the default here would shadow what the old key still means.
	legacy string
}

// known is the schema of settings.json. A key outside it is a client extension
// and passes through untouched.
var known = map[string]*field{
	"ui":                                     {kind: kindObject, fields: uiFields, def: groupDefaults(uiFields)},
	"appearance":                             {kind: kindString, def: "light"},
	"launchBehavior":                         {kind: kindString, def: "restoreLastProject"},
	"language":                               {kind: kindString}, // absent means follow the system, not English
	"lastProjectID":                          {kind: kindString},
	"defaultProjectDirectory":                {kind: kindString},
	"autoScan":                               {kind: kindBool, def: true},
	"autoScanDefaultDirectoryForNewProjects": {kind: kindBool, def: true},
	"defaultSessionAgent":                    {kind: kindString, def: "claudeCode"},
	"ignoreRules":                            stringList(".git", "node_modules", ".DS_Store"),
	"logLevel":                               {kind: kindString, def: "info"},
	"dataDirectoryOverride":                  {kind: kindString},
	"agents":                                 {kind: kindArray, pairs: true, elem: &field{kind: kindObject, fields: agentFields}, def: agentDefaults()},
	"terminal":                               {kind: kindObject, fields: terminalFields, def: groupDefaults(terminalFields)},
	"editor":                                 {kind: kindObject, fields: editorFields, def: groupDefaults(editorFields)},
	"git":                                    {kind: kindObject, fields: gitFields, def: groupDefaults(gitFields)},
	"quit":                                   {kind: kindObject, fields: quitFields, def: groupDefaults(quitFields)},
	"proxy":                                  {kind: kindObject, fields: proxyFields, def: groupDefaults(proxyFields)},
	"packageMirror":                          {kind: kindObject, fields: packageMirrorFields, def: groupDefaults(packageMirrorFields)},
	"updates":                                {kind: kindObject, fields: updatesFields, def: groupDefaults(updatesFields)},
	"notifications":                          {kind: kindObject, fields: notificationFields, def: groupDefaults(notificationFields)},
	"ai":                                     {kind: kindObject, fields: aiFields, def: groupDefaults(aiFields)},
	"completion":                             {kind: kindObject, fields: completionFields, def: groupDefaults(completionFields)},
	// Remote SSH: how long one bootstrap may take, and what ssh does with a
	// host key it has never seen.
	"remote": {kind: kindObject, fields: remoteFields, def: groupDefaults(remoteFields)},
	// Local phone pairing: only the non-sensitive listening port is stored.
	"pairing":               {kind: kindObject, fields: pairingFields, def: groupDefaults(pairingFields)},
	"externalEditorCommand": {kind: kindString},
	"agentSetupOffered":     {kind: kindBool, def: false},
	"sidePanelWidth":        {kind: kindNumber, def: 300.0},
	"sidePanelWidths":       {kind: kindObject, elem: &field{kind: kindNumber}, def: map[string]any{}},
	// The three markers carry no default: only the client knows whether its
	// migration ran, so an absent marker stays absent and reaches the client.
	"agentOptInMigrated":         {kind: kindBool},
	"sidePanelWidthMigrated":     {kind: kindBool},
	"terminalLineHeightMigrated": {kind: kindBool},
}

var remoteFields = map[string]*field{
	// The budget for bringing the server's daemon up: the ssh handshake, the
	// component install and the first daemon dial together.
	"connectTimeoutSeconds": {kind: kindInteger, def: 60},
	// accept-new trusts a host named here on first connect but refuses a
	// changed key; yes trusts anything; ask hands the decision to ssh, which a
	// windowed app has no terminal for.
	"hostKeyPolicy": {kind: kindString, def: "accept-new"},
}

var pairingFields = map[string]*field{
	"port": {kind: kindInteger, def: 8787},
}

var terminalFields = map[string]*field{
	"themes":             {kind: kindObject, fields: themeFields, def: map[string]any{"light": "light", "dark": "dark"}, legacy: "theme"},
	"theme":              {kind: kindString}, // the single palette older files carry
	"shell":              {kind: kindString},
	"fontName":           {kind: kindString},
	"fontSize":           {kind: kindNumber, def: 13.0},
	"lineHeight":         {kind: kindNumber, def: 1.2},
	"scrollbackLines":    {kind: kindInteger, def: 10000},
	"cursorStyle":        {kind: kindString, def: "blinkBlock"},
	"lightBackgroundHex": {kind: kindString, def: "FFFFFF"},
	"darkBackgroundHex":  {kind: kindString, def: "1E1E28"},
	"useMetalRenderer":   {kind: kindBool, def: true},
}

// editorFields is the file reader's own typography and editing aids. An absent
// fontName means the system's monospaced family, so it has no default to fill:
// other clients read empty and absent the same way.
var editorFields = map[string]*field{
	"fontName":            {kind: kindString},
	"fontSize":            {kind: kindNumber, def: 13.0},
	"lineHeight":          {kind: kindNumber, def: 1.5},
	"tabSize":             {kind: kindInteger, def: 0}, // 0 follows the language's default
	"softWrap":            {kind: kindBool, def: false},
	"lineNumbers":         {kind: kindString, def: "on"},  // on, relative, off
	"cursorStyle":         {kind: kindString, def: "bar"}, // bar, block, underline
	"highlightActiveLine": {kind: kindBool, def: true},
	"showWhitespace":      {kind: kindString, def: "selection"}, // none, selection, all
	"indentGuides":        {kind: kindBool, def: true},
	"autoCloseBrackets":   {kind: kindBool, def: true},
	"autosave":            {kind: kindBool, def: true},
	"formatOnSave":        {kind: kindBool, def: true},
	"organizeImports":     {kind: kindBool, def: true},
	"lsp":                 {kind: kindBool, def: true},
}

// gitFields is the Git workbench: the two column widths, the history page
// size, and the choices a commit and a network command make by default.
var gitFields = map[string]*field{
	"commitWidth":           {kind: kindNumber, def: 300.0},
	"detailsWidth":          {kind: kindNumber, def: 360.0},
	"logPageSize":           {kind: kindInteger, def: 200},
	"ignoreWhitespace":      {kind: kindBool, def: false},
	"pullMode":              {kind: kindString, def: "merge"}, // merge, rebase
	"signOff":               {kind: kindBool, def: false},
	"networkTimeoutSeconds": {kind: kindInteger, def: 300},
	"scanMaxDepth":          {kind: kindInteger, def: 2},
}

var themeFields = map[string]*field{
	"light": {kind: kindString, def: "light"},
	"dark":  {kind: kindString, def: "dark"},
}

// quitFields is the quit confirmation: whether it asks at all, and the answer
// it stopped asking for ("background" or "end").
var quitFields = map[string]*field{
	"asks":   {kind: kindBool, def: true},
	"choice": {kind: kindString, def: ""},
}

// updatesFields configures how self-updates reach GitHub releases: "auto"
// rotates China mirrors with direct fallback, "direct" skips mirrors, a mirror
// id pins one mirror, and "custom" uses customProxy.
var updatesFields = map[string]*field{
	"source":      {kind: kindString, def: "auto"},
	"customProxy": {kind: kindString, def: ""},
}

// proxyFields is the app-wide network proxy choice: follow the system, connect
// directly, or use url as an HTTP/SOCKS proxy.
var proxyFields = map[string]*field{
	"mode": {kind: kindString, def: "system"},
	"url":  {kind: kindString, def: ""},
}

// packageMirrorFields selects the npm registry for npx on each machine.
var packageMirrorFields = map[string]*field{
	"mode":        {kind: kindString, def: "auto"},
	"npmRegistry": {kind: kindString, def: ""},
}

var notificationFields = map[string]*field{
	"isEnabled":              {kind: kindBool, def: true},
	"doNotDisturb":           {kind: kindBool, def: false},
	"approval":               {kind: kindBool, def: true},
	"completion":             {kind: kindBool, def: true},
	"failure":                {kind: kindBool, def: true},
	"mesh":                   {kind: kindBool, def: true},
	"quota":                  {kind: kindBool, def: true},
	"quotaThreshold":         {kind: kindNumber, def: 80.0},
	"quietThreshold":         {kind: kindNumber, def: 8.0},
	"showsBanner":            {kind: kindBool, def: true}, // tintsWaitingTab's stored name
	"playsSound":             {kind: kindBool, def: true},
	"bouncesDockIcon":        {kind: kindBool, def: true},
	"usesNotificationCenter": {kind: kindBool, def: true},
}

var uiFields = map[string]*field{
	"conversationPreviews":     {kind: kindBool, def: false},
	"quickMentions":            {kind: kindBool, def: false},
	"compactConversations":     {kind: kindBool, def: false},
	"openReading":              {kind: kindBool, def: false},
	"chatFontSize":             {kind: kindInteger, def: 14},
	"showChatAvatars":          {kind: kindBool, def: true},
	"showChatTime":             {kind: kindBool, def: true},
	"expandChatTools":          {kind: kindBool, def: false},
	"modifierToSend":           {kind: kindBool, def: false},
	"showCollaborationSummary": {kind: kindBool, def: false},
}

var aiFields = map[string]*field{
	"sideQueryEnabled": {kind: kindBool, def: false},
	"baseURL":          {kind: kindString, def: "https://api.openai.com/v1"},
	"model":            {kind: kindString, def: ""},
	"temperature":      {kind: kindNumber, def: 0.3},
	"maxTokens":        {kind: kindInteger, def: 1024},
}

// completionFields is the code-completion feature: the two predictors, how
// often they run, and what never leaves the machine. The defaults are the
// design document's, and every one of them can be overridden here.
var completionFields = map[string]*field{
	"enabled":     {kind: kindBool, def: true},
	"mode":        {kind: kindString, def: "auto"}, // auto, fim, nes
	"model":       {kind: kindString, def: ""},     // empty follows the ai group's model
	"chatURL":     {kind: kindString, def: ""},     // empty follows the ai group's server
	"fimURL":      {kind: kindString, def: ""},     // empty is the ai server's completion endpoint
	"temperature": {kind: kindNumber, def: 0.0},
	"fim":         {kind: kindObject, fields: completionFIMFields, def: groupDefaults(completionFIMFields)},
	"nes":         {kind: kindObject, fields: completionNESFields, def: groupDefaults(completionNESFields)},
	"sched":       {kind: kindObject, fields: completionSchedFields, def: groupDefaults(completionSchedFields)},
	"privacy":     {kind: kindObject, fields: completionPrivacyFields, def: groupDefaults(completionPrivacyFields)},
}

var completionFIMFields = map[string]*field{
	"debounceMs":      {kind: kindInteger, def: 75},
	"timeoutMs":       {kind: kindInteger, def: 4000},
	"prefixLines":     {kind: kindInteger, def: 120},
	"prefixChars":     {kind: kindInteger, def: 3000},
	"suffixLines":     {kind: kindInteger, def: 40},
	"suffixChars":     {kind: kindInteger, def: 1000},
	"maxTokensSingle": {kind: kindInteger, def: 64},
	"maxTokensMulti":  {kind: kindInteger, def: 256},
}

var completionNESFields = map[string]*field{
	"debounceMs":        {kind: kindInteger, def: 120},
	"timeoutMs":         {kind: kindInteger, def: 6000},
	"regionUp":          {kind: kindInteger, def: 10},
	"regionDown":        {kind: kindInteger, def: 12},
	"contextBefore":     {kind: kindInteger, def: 60},
	"contextAfter":      {kind: kindInteger, def: 30},
	"historyMaxEdits":   {kind: kindInteger, def: 6},
	"historyMaxChars":   {kind: kindInteger, def: 2400},
	"inputBudgetTokens": {kind: kindInteger, def: 4000},
	"maxChangedLines":   {kind: kindInteger, def: 15},
}

var completionSchedFields = map[string]*field{
	"maxConcurrent":       {kind: kindInteger, def: 4},
	"cacheSize":           {kind: kindInteger, def: 256},
	"breakerFailures":     {kind: kindInteger, def: 3},
	"breakerPauseSeconds": {kind: kindInteger, def: 10},
}

var completionPrivacyFields = map[string]*field{
	"maxFileBytes": {kind: kindInteger, def: 400000},
	"excludeGlobs": stringList("**/.env*", "**/*.pem", "**/*secret*", "**/id_rsa*"),
	"logSource":    {kind: kindBool, def: false},
}

var agentFields = map[string]*field{
	"kind":                      {kind: kindString},
	"isEnabled":                 {kind: kindBool, def: false},
	"executablePath":            {kind: kindString},
	"extraArguments":            stringList(),
	"sessionsDirectoryOverride": {kind: kindString},
	"accentHex":                 {kind: kindString},
}

func stringList(values ...string) *field {
	f := &field{kind: kindArray, elem: &field{kind: kindString}}
	if values != nil {
		f.def = toAny(values)
	}
	return f
}

func toAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// groupDefaults is one object's fresh-install value, read off the same field
// table that validates it, so a default cannot drift from its type.
func groupDefaults(fields map[string]*field) map[string]any {
	out := map[string]any{}
	fillObject(out, fields)
	return out
}

// builtinAgents is AgentKind.builtInCases: the order every menu lists them in.
var builtinAgents = []string{"claudeCode", "codex", "openCode", "deepSeek", "antigravity", "omp"}

// agentDefaults is AgentSettings.defaults(): every built-in, off, in menu order.
func agentDefaults() []any {
	out := make([]any, 0, 2*len(builtinAgents))
	for _, kind := range builtinAgents {
		entry := map[string]any{"kind": kind}
		fillObject(entry, agentFields)
		out = append(out, kind, entry)
	}
	return out
}

// defaultValues is a fresh install: every default, no migration marker.
func defaultValues() map[string]any {
	return groupDefaults(known)
}

// fillObject fills absent or null known keys with their Swift defaults.
func fillObject(object map[string]any, fields map[string]*field) {
	for name, f := range fields {
		value, ok := object[name]
		if !ok || value == nil {
			if f.def == nil || legacyPresent(object, f) {
				continue
			}
			object[name] = deepCopy(f.def)
			continue
		}
		fillValue(value, f)
	}
}

// legacyPresent reports whether an older spelling of a key is already there.
func legacyPresent(object map[string]any, f *field) bool {
	if f.legacy == "" {
		return false
	}
	value, ok := object[f.legacy]
	return ok && value != nil
}

func fillValue(value any, f *field) {
	switch f.kind {
	case kindArray:
		list, ok := value.([]any)
		if !ok {
			return
		}
		start, step := 0, 1
		if f.pairs {
			start, step = 1, 2
		}
		for i := start; i < len(list); i += step {
			if object, ok := list[i].(map[string]any); ok && f.elem.fields != nil {
				fillObject(object, f.elem.fields)
			}
		}
	case kindObject:
		object, ok := value.(map[string]any)
		if !ok {
			return
		}
		if f.fields != nil {
			fillObject(object, f.fields)
			return
		}
		for _, item := range object {
			if nested, ok := item.(map[string]any); ok && f.elem.fields != nil {
				fillObject(nested, f.elem.fields)
			}
		}
	}
}

// validateObject checks the known keys present here; unknown keys are the
// client's and are not judged. prefix is empty or ends with a dot.
func validateObject(object map[string]any, fields map[string]*field, prefix string) error {
	for name, f := range fields {
		if value, ok := object[name]; ok && value != nil {
			if err := validateValue(value, f, prefix+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateValue(value any, f *field, path string) error {
	switch f.kind {
	case kindBool:
		if _, ok := value.(bool); !ok {
			return typeError(path, "a boolean", value)
		}
	case kindString:
		if _, ok := value.(string); !ok {
			return typeError(path, "a string", value)
		}
	case kindNumber:
		if !isNumber(value) {
			return typeError(path, "a number", value)
		}
	case kindInteger:
		if !isInteger(value) {
			return typeError(path, "an integer", value)
		}
	case kindDate:
		if !isSwiftDate(value) {
			return fmt.Errorf("%s: want an ISO-8601 UTC timestamp such as 2026-10-21T10:00:00Z", path)
		}
	case kindArray:
		list, ok := value.([]any)
		if !ok {
			return typeError(path, "an array", value)
		}
		if f.pairs {
			return validatePairs(list, f, path)
		}
		for i, item := range list {
			if err := validateValue(item, f.elem, indexPath(path, i)); err != nil {
				return err
			}
		}
	case kindObject:
		object, ok := value.(map[string]any)
		if !ok {
			return typeError(path, "an object", value)
		}
		if f.fields != nil {
			return validateObject(object, f.fields, path+".")
		}
		for name, item := range object {
			if err := validateValue(item, f.elem, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePairs(list []any, f *field, path string) error {
	if len(list)%2 != 0 {
		return fmt.Errorf("%s: want name/value pairs, got %d values", path, len(list))
	}
	for i := 0; i < len(list); i += 2 {
		name, ok := list[i].(string)
		if !ok || name == "" {
			return typeError(indexPath(path, i), "a non-empty name", list[i])
		}
		object, ok := list[i+1].(map[string]any)
		entry := path + "[" + name + "]"
		if !ok {
			return typeError(entry, "an object", list[i+1])
		}
		if err := validateObject(object, f.elem.fields, entry+"."); err != nil {
			return err
		}
	}
	return nil
}

func indexPath(path string, index int) string {
	return fmt.Sprintf("%s[%d]", path, index)
}

func typeError(path, want string, value any) error {
	return fmt.Errorf("%s: want %s, got %s", path, want, jsonKind(value))
}

func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case string:
		return "a string"
	case json.Number, float64, float32, int, int32, int64, uint, uint32, uint64:
		return "a number"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", value)
}

func isNumber(value any) bool {
	switch number := value.(type) {
	case json.Number:
		_, err := number.Float64()
		return err == nil
	case float64:
		return !math.IsNaN(number) && !math.IsInf(number, 0)
	case float32:
		return isNumber(float64(number))
	case int, int32, int64, uint, uint32, uint64:
		return true
	}
	return false
}

func isInteger(value any) bool {
	switch number := value.(type) {
	case json.Number:
		if _, err := number.Int64(); err == nil {
			return true
		}
		parsed, err := number.Float64()
		return err == nil && parsed == math.Trunc(parsed)
	case float64:
		return !math.IsNaN(number) && !math.IsInf(number, 0) && number == math.Trunc(number)
	case float32:
		return isInteger(float64(number))
	case int, int32, int64, uint, uint32, uint64:
		return true
	}
	return false
}

// isSwiftDate accepts any RFC 3339 timestamp: Foundation writes whole seconds,
// but refusing a fractional one would take the whole file down over a spelling
// the Go side does not read.
func isSwiftDate(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	if _, err := time.Parse(swiftDateLayout, text); err == nil {
		return true
	}
	_, err := time.Parse(time.RFC3339Nano, text)
	return err == nil
}

func deepCopy(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = deepCopy(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = deepCopy(item)
		}
		return out
	}
	return value
}
