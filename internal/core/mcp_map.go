package core

import (
	"encoding/json"
	"fmt"
	"slices"
)

type consolidatedSpec struct {
	single string
	field  string
	ops    map[string]string
}

var consolidatedMCPTools = map[string]consolidatedSpec{
	"me_read":                    {field: "view", ops: map[string]string{"profile": "me_get", "memberships": "me_memberships", "conversations": "me_conversations", "credentials": "credential_list"}},                                                                                                          //nolint:gosec // MCP tool dispatch names, not credentials.
	"credential_manage":          {field: "action", ops: map[string]string{"issue_token": "credential_issue_token", "set_password": "credential_set_password", "revoke": "credential_revoke"}},                                                                                                                  //nolint:gosec // MCP tool dispatch names, not credentials.
	"agent_read":                 {field: "view", ops: map[string]string{"list": "agent_list", "get": "agent_get", "credentials": "agent_list_credentials"}},                                                                                                                                                    //nolint:gosec // MCP tool dispatch names, not credentials.
	"agent_manage":               {field: "action", ops: map[string]string{"create": "agent_create", "update": "agent_update", "suspend": "agent_suspend", "reactivate": "agent_reactivate", "withdraw": "agent_withdraw", "issue_token": "agent_issue_token", "revoke_credential": "agent_revoke_credential"}}, //nolint:gosec // MCP tool dispatch names, not credentials.
	"oauth_client_manage":        {field: "action", ops: map[string]string{"create": "oauth_client_create", "rotate": "oauth_client_rotate", "revoke": "oauth_client_revoke"}},
	"actor_read":                 {field: "view", ops: map[string]string{"get": "actor_get", "list": "actor_list", "credentials": "actor_list_credentials", "lookup": "actor_lookup_by_email"}}, //nolint:gosec // MCP tool dispatch names, not credentials.
	"actor_manage":               {field: "action", ops: map[string]string{"register": "actor_register", "update": "actor_update", "suspend": "actor_suspend", "reactivate": "actor_reactivate"}},
	"actor_credential_manage":    {field: "action", ops: map[string]string{"issue_token": "actor_issue_token", "revoke": "actor_revoke_credential", "link_sso": "actor_link_sso", "invite": "actor_invite", "invite_new": "actor_invite_new"}},
	"preset_write":               {field: "action", ops: map[string]string{"create": "preset_create", "update": "preset_update"}},
	"service_credential_read":    {single: "service_list_credentials"},
	"service_credential_manage":  {field: "action", ops: map[string]string{"issue": "service_issue_credential", "revoke": "service_revoke_credential"}},
	"sso_read":                   {field: "view", ops: map[string]string{"list": "sso_list", "get": "sso_get", "test": "sso_test"}},
	"sso_manage":                 {field: "action", ops: map[string]string{"create": "sso_create", "update": "sso_update", "set_enabled": "sso_set_enabled", "delete": "sso_delete"}},
	"transcription_admin_read":   {field: "view", ops: map[string]string{"settings": "document_text_admin_settings", "jobs": "document_text_admin_jobs"}},
	"transcription_admin_update": {single: "document_text_admin_update"},
	"transcription_admin_test":   {single: "document_text_admin_test"},
	"department_read":            {field: "view", ops: map[string]string{"list": "department_list", "tree": "department_list_tree", "admins": "department_list_admins"}},
	"department_manage":          {field: "action", ops: map[string]string{"create": "department_create", "update": "department_update", "move": "department_move", "add_admin": "department_add_admin", "remove_admin": "department_remove_admin"}},
	"course_read":                {field: "view", ops: map[string]string{"get": "course_get", "list": "course_list"}},
	"course_admin_manage":        {field: "action", ops: map[string]string{"create": "course_create", "update": "course_update", "activate": "course_activate", "archive": "course_archive", "move": "course_move", "seat_instructor": "course_seat_instructor"}},
	"join_link_list":             {single: "course_join_link_list"},
	"join_link_manage":           {field: "action", ops: map[string]string{"create": "course_join_link_create", "revoke": "course_join_link_revoke"}},
	"member_read":                {field: "view", ops: map[string]string{"list": "member_list", "get": "member_get", "lookup_actor": "member_lookup_actor", "delegate_defaults": "member_delegate_defaults"}},
	"member_manage":              {field: "action", ops: map[string]string{"add": "member_add", "pause": "member_pause", "resume": "member_resume", "remove": "member_remove", "set_role": "member_set_role", "update_perms": "member_update_perms", "update_perms_bulk": "member_update_perms_bulk", "rescope": "member_rescope"}},
	"component_write":            {field: "action", ops: map[string]string{"create": "component_create", "update": "component_update", "move": "component_move"}},
	"assignment_read":            {field: "view", ops: map[string]string{"list": "assignment_list", "get": "assignment_get", "delete_preview": "assignment_delete_preview"}},
	"assignment_write":           {field: "action", ops: map[string]string{"create": "assignment_create", "update": "assignment_update", "publish": "assignment_publish", "unpublish": "assignment_unpublish", "delete": "assignment_delete"}},
	"group_read":                 {field: "view", ops: map[string]string{"list": "group_set_list", "get": "group_set_get"}},
	"group_manage":               {field: "action", ops: map[string]string{"create_set": "group_set_create", "update_set": "group_set_update", "create_group": "group_create", "update_group": "group_update", "set_members": "group_set_members", "split": "group_split"}},
	"submission_read":            {field: "view", ops: map[string]string{"list": "submission_list", "get": "submission_get", "roster": "submission_roster"}},
	"submission_write":           {field: "action", ops: map[string]string{"create": "submission_create", "update_draft": "submission_update_draft", "submit": "submission_submit"}},
	"submission_manage":          {field: "action", ops: map[string]string{"set_lateness": "submission_set_lateness", "record_missing": "submission_record_missing", "set_members": "submission_set_members"}},
	"document_read":              {field: "view", ops: map[string]string{"list": "document_list", "get": "document_get", "versions": "document_versions", "file": "document_file", "text": "document_text"}},
	"materials_search":           {single: "course_materials_search"},
	"document_write":             {field: "action", ops: map[string]string{"create": "document_create", "add_version": "document_add_version", "publish": "document_publish", "update": "document_update", "archive": "document_archive", "unarchive": "document_unarchive", "text_update": "document_text_update", "text_retranscribe": "document_text_retranscribe", "rendition_retry": "document_rendition_retry"}},
	"grade_read":                 {field: "view", ops: map[string]string{"list": "grade_list", "get": "grade_get", "gradebook": "gradebook_get"}},
	"grade_write":                {field: "action", ops: map[string]string{"submit": "grade_submit", "regrade": "grade_regrade", "adjust": "grade_adjust"}},
	"grade_release":              {field: "action", ops: map[string]string{"post": "grade_post", "undo_ungraded_as_zero": "grade_undo_ungraded_as_zero", "apply_peer": "grade_apply_peer"}},
	"grade_total_manage":         {field: "action", ops: map[string]string{"override": "grade_override_total", "clear_override": "grade_clear_override", "comment": "grade_comment_total"}},
	"peer_read":                  {field: "view", ops: map[string]string{"form": "peer_form_get", "results": "peer_review_results"}},
	"action_list":                {field: "view", ops: map[string]string{"mine": "action_list_mine", "proposed": "action_list_proposed", "pending_review": "action_list_pending_review"}},
	"action_judge":               {field: "action", ops: map[string]string{"decide": "action_decide", "review": "action_review"}},
	"conversation_read":          {field: "view", ops: map[string]string{"list": "conversation_list", "get": "conversation_get", "messages": "conversation_messages", "attachment": "conversation_attachment", "respondents": "conversation_respondents", "upload_url": "conversation_upload_url"}},
	"conversation_ask":           {field: "action", ops: map[string]string{"open": "conversation_open", "ask": "conversation_ask"}},
	"conversation_manage":        {field: "action", ops: map[string]string{"close": "conversation_close", "retract": "conversation_retract", "mark_read": "conversation_mark_read", "rendition_retry": "conversation_rendition_retry"}},
	"memory_read":                {field: "view", ops: map[string]string{"search": "memory_search", "list": "memory_list", "get": "memory_get"}},
	"memory_write":               {field: "action", ops: map[string]string{"write": "memory_write", "update": "memory_update", "forget": "memory_forget"}},
}

// HasMCPTool reports whether the underlying REST catalogue supports an MCP tool
// (either directly or via a consolidated MCP dispatch mapping) of the given kind.
func (c *Catalogue) HasMCPTool(mcpName, kind string) bool {
	if c == nil {
		return false
	}
	if spec, ok := consolidatedMCPTools[mcpName]; ok {
		if spec.single != "" {
			t, found := c.Tool(spec.single)
			return found && t.Kind == kind
		}
		for _, restName := range spec.ops {
			if t, found := c.Tool(restName); found && t.Kind == kind {
				return true
			}
		}
		return false
	}
	t, found := c.Tool(mcpName)
	return found && t.Kind == kind
}

// resolveRESTTool resolves either a consolidated MCP call (tool, view/action)
// or a direct registry tool name into the matching CatalogueTool and cleaned JSON args.
func (c *Catalogue) resolveRESTTool(tool string, args json.RawMessage) (CatalogueTool, json.RawMessage, error) {
	spec, isConsolidated := consolidatedMCPTools[tool]
	if !isConsolidated {
		t, ok := c.Tool(tool)
		if !ok {
			return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s is not in Core's catalogue", clip(tool, 64))}
		}
		return t, args, nil
	}
	if spec.single != "" {
		t, ok := c.Tool(spec.single)
		if !ok {
			return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s (%s) is not in Core's catalogue", clip(tool, 64), spec.single)}
		}
		return t, args, nil
	}
	fields, err := objectFields(args)
	if err != nil {
		return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s: the arguments: %v", tool, err)}
	}
	idx := indexOf(fields, spec.field)
	if idx < 0 {
		// Handle legacy direct REST calls to memory_write when no "action" is supplied.
		if t, ok := c.Tool(tool); ok {
			return t, args, nil
		}
		return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s: %s is required", tool, spec.field)}
	}
	var key string
	if err := json.Unmarshal(fields[idx].raw, &key); err != nil {
		return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s: %s must be a string", tool, spec.field)}
	}
	restName, ok := spec.ops[key]
	if !ok {
		return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s: unknown %s %q", tool, spec.field, key)}
	}
	t, found := c.Tool(restName)
	if !found {
		return CatalogueTool{}, nil, &ProtocolError{Message: fmt.Sprintf("%s (%s) is not in Core's catalogue", clip(tool, 64), restName)}
	}
	clean := objectBody(slices.Delete(fields, idx, idx+1))
	return t, clean, nil
}
