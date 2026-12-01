# civil-os's default authorization policy, embedded in the gateway.
#
# The gateway evaluates data.civil_os.authz for every authenticated request
# and reads:
#   allow  boolean, required: whether the request may go ahead;
#   rule   string, optional: a short name for the rule that decided, logged
#          as authz.rule.
#
# Input (docs/architecture.md, "Authorization"):
#   input.caller   the caller's claims: sub, email, email_verified,
#                  preferred_username, groups. Policies must not assume it's
#                  present: a later version may send anonymous callers.
#   input.request  for an RPC: kind "rpc", service, method, http_method, path.
#                  For a tile: kind "tiles", source, http_method, path.
#
# This default lets any authenticated caller do anything, except admin APIs
# (admin.rego), which need the admin group. A deployment replaces these files
# with its own through CIVIL_OS_GATEWAY_POLICY_DIR.
package civil_os.authz

default allow := false

admin_request if {
	input.request.kind == "rpc"
	input.request.service in admin_services
}

allow if {
	input.caller
	not admin_request
}

allow if {
	admin_request
	admin_group in input.caller.groups
}

default rule := "default-deny"

rule := "admin" if {
	admin_request
	allow
}

rule := "authenticated" if {
	not admin_request
	allow
}
