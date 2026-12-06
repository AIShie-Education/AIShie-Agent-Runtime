package chatwire

import (
	"slices"
	"sort"
	"strings"

	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/chat"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/config"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/core"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/runner"
)

// gate is the smallest extraction of the old worker's tool permission table.
// Core still authorizes every call; this table only prevents the model being
// offered a call its current seat could never make.
type gate struct {
	any []string
	all []string
}

func (g gate) allowed(perms map[string]string) bool {
	if len(g.any)+len(g.all) == 0 {
		return false
	}
	allowed := func(name string) bool {
		switch perms[name] {
		case core.LevelConfirmRequired, core.LevelPendingReview, core.LevelAutonomous:
			return true
		default:
			return false
		}
	}
	return (len(g.any) == 0 || slices.ContainsFunc(g.any, allowed)) &&
		!slices.ContainsFunc(g.all, func(name string) bool { return !allowed(name) })
}

var readGates = map[string]gate{
	"course_read":      {any: []string{"document_read"}},
	"materials_search": {any: []string{"document_read", "rubric_read"}},
	"document_read":    {any: []string{"document_read", "rubric_read", "submission_read", "grade_read", "document_read_draft"}},
	"assignment_read":  {any: []string{"document_read", "assignment_write"}},
	"submission_read":  {any: []string{"submission_read"}},
	"grade_read":       {any: []string{"grade_read"}},
	"component_tree":   {any: []string{"grade_read"}},
	"member_read":      {any: []string{"member_read", "member_manage"}},
	"action_list":      {any: []string{"action_decide"}},
	"action_get":       {any: []string{"action_decide"}},
	"join_link_list":   {any: []string{"member_invite"}},
	"group_read":       {any: []string{"document_read"}},
	"peer_read":        {any: []string{"document_read", "grade_submit", "grade_post"}},
}

var writeGates = map[string]gate{
	"assignment_write":      {any: []string{"assignment_write"}},
	"component_write":       {any: []string{"assignment_write"}},
	"document_write":        {any: []string{"document_write", "submission_write", "grade_submit"}},
	"group_manage":          {any: []string{"assignment_write"}},
	"peer_form_set":         {any: []string{"assignment_write"}},
	"group_sign_up":         {any: []string{"submission_write"}},
	"grade_write":           {any: []string{"grade_submit", "grade_post"}},
	"grade_release":         {any: []string{"grade_submit", "grade_post"}},
	"grade_total_manage":    {all: []string{"grade_submit", "grade_post"}},
	"submission_write":      {any: []string{"submission_write"}},
	"submission_manage":     {any: []string{"grade_submit"}},
	"member_manage":         {any: []string{"member_manage"}},
	"course_update_details": {any: []string{"member_manage"}},
	"join_link_manage":      {any: []string{"member_invite"}},
	"action_judge":          {any: []string{"action_decide"}},
}

var defaultReads = []string{
	"course_read", "materials_search", "document_read", "assignment_read",
	"submission_read", "grade_read", "component_tree", "member_read",
	"action_list", "action_get", "join_link_list", "group_read", "peer_read",
}

// This mirrors the Runner's independent deny guard. It is checked here too so
// a broad configured allow can never put one of these names in AllowedTools.
var builtinDeny = []string{
	"conversation_*", "memory_*", "event_list", "action_withdraw",
	"actor_*", "agent_*", "credential_*", "oauth_client_*", "me_*", "service_*", "agent_runtime_*", "sso_*", "transcription_*",
	"preset_*", "term_*", "department_*", "course_admin_manage", "document_upload_url", "document_purge",
	"member_add_delegate", "member_reset_password", "peer_review_submit",
}

func deniedBy(name string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			return strings.HasPrefix(name, prefix)
		}
		return name == pattern
	})
}

func defaultAllow() []string {
	out := slices.Clone(defaultReads)
	for name := range writeGates {
		out = append(out, name)
	}
	sort.Strings(out[len(defaultReads):])
	return out
}

type toolPolicy struct {
	allowed []string
	denied  []string
	writes  bool
	reads   []string
	changes []string
	seat    runner.Seat
}

func policyFor(eff *config.Effective, membership core.Membership, grant chat.Grant, hosted *config.Hosted) toolPolicy {
	p := toolPolicy{
		denied: slices.Clone(eff.Tools.Deny),
		seat: runner.Seat{
			SelfMemberID: grant.SelfMemberID, PrincipalMemberID: grant.PrincipalMemberID,
			OpenerMemberID: grant.OpenerMemberID, ActionDecideLevel: grant.ActionDecideLevel,
		},
	}
	if eff.Tools.Writes && eff.Tools.Mode != config.ToolsNone {
		p.writes = grant.PrincipalMemberID != "" && grant.OpenerMemberID == grant.PrincipalMemberID ||
			grant.PrincipalMemberID == "" && hosted == nil
	}
	if eff.Tools.Mode == config.ToolsNone {
		return p
	}
	allow := eff.Tools.Allow
	if len(allow) == 0 {
		allow = defaultAllow()
	}
	seen := make(map[string]bool, len(allow))
	for _, name := range allow {
		if seen[name] {
			continue
		}
		seen[name] = true
		g, isRead := readGates[name]
		kindWrite := false
		if !isRead {
			g, kindWrite = writeGates[name]
		}
		if (!isRead && !kindWrite) || !g.allowed(membership.Perms) || deniedBy(name, eff.Tools.Deny) ||
			deniedBy(name, builtinDeny) || kindWrite && !p.writes {
			continue
		}
		p.allowed = append(p.allowed, name)
		if kindWrite {
			p.changes = append(p.changes, name)
		} else {
			p.reads = append(p.reads, name)
		}
	}
	sort.Strings(p.allowed)
	sort.Strings(p.reads)
	sort.Strings(p.changes)
	return p
}
