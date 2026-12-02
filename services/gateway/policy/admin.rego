# Admin APIs in civil-os's default policy (authz.rego).
package civil_os.authz

# Callers in this group may call admin services. Deployments name their own
# group in their own policy files.
admin_group := "civil-os-admins"

# Fully qualified names of the public services that only admins may call.
# None yet: DexService, the only one, was removed from the public API
# (docs/archive/remove-dex-service/spec.md).
admin_services := set()
