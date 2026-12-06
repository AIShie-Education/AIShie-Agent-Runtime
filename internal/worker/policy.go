// Package worker computes the least-privilege tool policy sent to the
// TypeScript runner. The runner enforces the same allow/deny and write guards
// again when it executes MCP calls.
//
// A seat is offered
//
//	toolset(seat) = { t in the catalogue | t's gate is allowed by the seat's perms,
//	                  t in allow, not in deny, not in the built-in deny list,
//	                  and t is a read, or a write in a conversation that may have them }
//
// Which conversations may have writes is the worker's to say (ReadWrite):
// only one the agent's owner opened, and only while tools.writes is on.
// Every call the model makes is checked again before it reaches Core: the
// tool must be one offered, its arguments a JSON object that Core's own
// schema takes once the runtime has set course_id, and the tool not denied;
// a member write must leave alone the agent's own seat and those of the
// people it acts for (SeatGuard); a write is bound to the idempotency key
// the runtime gives it, and counted against the answer's writes. Core's
// permissions stand over all of it: a write at confirm_required comes back
// proposed and waits for a person, at autonomous it is executed, and denied
// is refused. The runtime only narrows what Core allows.
package worker

import (
	"slices"
	"strings"

	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/config"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/core"
	runtimeRunner "github.com/AIShie-Education/AIShie-Agent-Runtime/internal/runner"
)

// Gate is the permissions that let a seat be offered a tool, as Core's own
// declaration of the tool checks them (its tool.Gate): allowed when any one
// of Any is not denied in the seat's perms, and every one of All is not
// either. A single-permission gate is an Any of one; Core's gates of
// several permissions without Any (grade.regrade's) are All.
type Gate struct {
	Any []string
	All []string
}

// Allowed reports whether perms, a seat's permission-to-level map from
// me_memberships, lets the gate through. A permission missing from perms is
// denied, and so is a level the runtime does not know: the runtime never
// reads more into a seat than Core wrote there. A gate that names no
// permission lets nothing through.
func (g Gate) Allowed(perms map[string]string) bool {
	if len(g.Any)+len(g.All) == 0 {
		return false
	}
	allowed := func(p string) bool {
		switch perms[p] {
		case core.LevelConfirmRequired, core.LevelPendingReview, core.LevelAutonomous:
			return true
		}
		return false
	}
	return (len(g.Any) == 0 || slices.ContainsFunc(g.Any, allowed)) && !slices.ContainsFunc(g.All, func(p string) bool { return !allowed(p) })
}

// Gates are the permission gates of the read tools a model may be offered,
// kept by hand because GET /v1/tools does not name them (§4, §10 item 2):
// each is the permissions Core's declaration of the tool checks
// (internal/tools in AIShie-Core). CheckCatalogue holds them to the
// catalogue whenever its hash changes. A tool with no gate here or in
// WriteGates is never offered: event_list and action_list_mine, which §4
// gates on document_read, are left out with BuiltinDeny's reason.
var Gates = map[string]Gate{
	"course_read":      {Any: []string{"document_read"}},
	"materials_search": {Any: []string{"document_read", "rubric_read"}},
	"document_read":    {Any: []string{"document_read", "rubric_read", "submission_read", "grade_read", "document_read_draft"}},
	"assignment_read":  {Any: []string{"document_read", "assignment_write"}},
	"submission_read":  {Any: []string{"submission_read"}},
	"grade_read":       {Any: []string{"grade_read"}},
	"component_tree":   {Any: []string{"grade_read"}},
	"member_read":      {Any: []string{"member_read", "member_manage"}},
	"action_list":      {Any: []string{"action_decide"}},
	"action_get":       {Any: []string{"action_decide"}},
	"join_link_list":   {Any: []string{"member_invite"}},
	"group_read":       {Any: []string{"document_read"}},
	"peer_read":        {Any: []string{"document_read", "grade_submit", "grade_post"}},
}

// WriteGates are the permission gates of the consolidated MCP write tools a model may be offered.
var WriteGates = map[string]Gate{
	"assignment_write":      {Any: []string{"assignment_write"}},
	"component_write":       {Any: []string{"assignment_write"}},
	"document_write":        {Any: []string{"document_write", "submission_write", "grade_submit"}},
	"group_manage":          {Any: []string{"assignment_write"}},
	"peer_form_set":         {Any: []string{"assignment_write"}},
	"group_sign_up":         {Any: []string{"submission_write"}},
	"grade_write":           {Any: []string{"grade_submit", "grade_post"}},
	"grade_release":         {Any: []string{"grade_submit", "grade_post"}},
	"grade_total_manage":    {All: []string{"grade_submit", "grade_post"}},
	"submission_write":      {Any: []string{"submission_write"}},
	"submission_manage":     {Any: []string{"grade_submit"}},
	"member_manage":         {Any: []string{"member_manage"}},
	"course_update_details": {Any: []string{"member_manage"}},
	"join_link_manage":      {Any: []string{"member_invite"}},
	"action_judge":          {Any: []string{"action_decide"}},
}

// DefaultAllow is the allowlist when an agent's configuration names none.
var DefaultAllow = append(slices.Clone(defaultReads), sortedKeys(WriteGates)...)

var defaultReads = []string{
	"course_read", "materials_search", "document_read", "assignment_read",
	"submission_read", "grade_read", "component_tree", "member_read",
	"action_list", "action_get", "join_link_list", "group_read", "peer_read",
}

// BuiltinDeny is never offered to a model, whatever the configuration or
// the seat's perms say (§6.1, design §4). Sub-operations within mixed tools
// (such as action_list.mine or member_read.delegate_defaults) are additionally
// enforced in the runner via DENIED_SUBOPS.
var BuiltinDeny = []string{
	"conversation_*",
	"memory_*",
	"event_list",
	"action_withdraw",
	"actor_*",
	"agent_*",
	"credential_*",
	"oauth_client_*",
	"me_*",
	"service_*",
	"agent_runtime_*",
	"sso_*",
	"transcription_*",
	"preset_*",
	"term_*",
	"department_*",
	"course_admin_manage",
	"document_upload_url",
	"document_purge",
	"member_add_delegate",
	"member_reset_password",
	"peer_review_submit",
}

// BuiltinDenied reports whether name is on the built-in deny list.
func BuiltinDenied(name string) bool { return denied(name, BuiltinDeny) }

// denied reports whether a deny list covers name: an entry ending in *
// covers every name it begins, any other only itself. Core's names never
// hold a *, so an entry cannot mean both. A configured list is read the same
// way as the built-in one: an operator's grade_* must take the grade tools
// away, not match nothing and leave them offered.
func denied(name string, list []string) bool {
	return slices.ContainsFunc(list, func(pattern string) bool {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			return strings.HasPrefix(name, prefix)
		}
		return name == pattern
	})
}

// gateOf is name's gate and kind: a read's from Gates, a write's from
// WriteGates.
func gateOf(name string) (Gate, string, bool) {
	if g, ok := Gates[name]; ok {
		return g, KindRead, true
	}
	if g, ok := WriteGates[name]; ok {
		return g, KindWrite, true
	}
	return Gate{}, "", false
}

// Bound are the arguments the runtime sets and the model never sees: the
// course is always the conversation's, keys are the runtime's, and so is
// what a write revises, which the runtime names for its own answers alone
// and never for a model's write (§2.2, §3.8 step 1).
var Bound = []string{"course_id", "idempotency_key", "revises"}

// Kinds of tool, as the catalogue names them.
const (
	KindRead  = "read"
	KindWrite = "write"
)

// Policy is the least-privilege tool and seat policy of one runner request.
type Policy struct {
	AllowedTools []string
	DeniedTools  []string
	AllowWrites  bool
	Seat         runtimeRunner.Seat
}

// ForSeat computes a seat's policy with writes explicitly enabled or disabled.
// Unknown tools and tools missing from the live catalogue are never offered.
func ForSeat(cat *core.Catalogue, eff *config.Effective, m core.Membership, writes bool) Policy {
	p := Policy{DeniedTools: slices.Clone(eff.Tools.Deny), AllowWrites: writes,
		Seat: runtimeRunner.Seat{SelfMemberID: m.MemberID, ActionDecideLevel: m.Perms["action_decide"]}}
	if m.PrincipalMemberID != nil {
		p.Seat.PrincipalMemberID = *m.PrincipalMemberID
	}
	if eff.Tools.Mode == config.ToolsNone {
		return p
	}
	allow := eff.Tools.Allow
	if len(allow) == 0 {
		allow = DefaultAllow
	}
	seen := map[string]bool{}
	for _, name := range allow {
		if seen[name] {
			continue
		}
		seen[name] = true
		gate, kind, ok := gateOf(name)
		if !ok || !gate.Allowed(m.Perms) || denied(name, eff.Tools.Deny) || BuiltinDenied(name) || kind == KindWrite && !writes {
			continue
		}
		if !cat.HasMCPTool(name, kind) {
			continue
		}
		p.AllowedTools = append(p.AllowedTools, name)
	}
	slices.Sort(p.AllowedTools)
	return p
}

// ForConversation computes a seat's policy for one opener and binds the
// opener to the runner's SeatGuard.
func ForConversation(cat *core.Catalogue, a *config.Agent, eff *config.Effective, m core.Membership, opener string) Policy {
	p := ForSeat(cat, eff, m, WritesAllowed(a, eff.Tools, m, opener))
	p.Seat.OpenerMemberID = opener
	return p
}

// WritesAllowed reports whether this conversation may offer the seat's
// writes: only its owner's, and only when tools.writes is on.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func WritesAllowed(a *config.Agent, tools config.Tools, m core.Membership, opener string) bool {
	if !tools.Writes || tools.Mode == config.ToolsNone {
		return false
	}
	if m.PrincipalMemberID != nil && *m.PrincipalMemberID != "" {
		return opener == *m.PrincipalMemberID
	}
	// An operator's unowned agent has no principal whose conversations can be
	// distinguished; preserve its explicit configuration. A hosted agent
	// always has an owner, so an unowned seat never receives writes.
	return a.Hosted == nil
}
