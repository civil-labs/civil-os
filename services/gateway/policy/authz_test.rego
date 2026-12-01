# Tests for civil-os's default policy: opa test services/gateway/policy
package civil_os.authz_test

import data.civil_os.authz

caller := {
	"sub": "alice",
	"email": "alice@example.com",
	"email_verified": true,
	"preferred_username": "alice",
	"groups": ["staff"],
}

admin := object.union(caller, {"groups": ["staff", "civil-os-admins"]})

read := {
	"kind": "rpc",
	"service": "civil.public.parcels.v1.ParcelsService",
	"method": "GetParcel",
	"http_method": "POST",
	"path": "/civil.public.parcels.v1.ParcelsService/GetParcel",
}

write := {
	"kind": "rpc",
	"service": "civil.public.addresses.v1.AddressesService",
	"method": "CreateAddress",
	"http_method": "POST",
	"path": "/civil.public.addresses.v1.AddressesService/CreateAddress",
}

tile := {
	"kind": "tiles",
	"source": "get_parcel_tiles",
	"http_method": "GET",
	"path": "/tiles/get_parcel_tiles/14/4512/6780",
}

# A made-up admin service: the default set is empty.
admin_rpc := {
	"kind": "rpc",
	"service": "civil.public.example.v1.ExampleAdminService",
	"method": "DoAdminThing",
	"http_method": "POST",
	"path": "/civil.public.example.v1.ExampleAdminService/DoAdminThing",
}

admin_services := {"civil.public.example.v1.ExampleAdminService"}

test_caller_can_read if {
	authz.allow with input as {"caller": caller, "request": read}
	authz.rule == "authenticated" with input as {"caller": caller, "request": read}
}

test_caller_can_write if {
	authz.allow with input as {"caller": caller, "request": write}
}

test_caller_can_fetch_tiles if {
	authz.allow with input as {"caller": caller, "request": tile}
}

test_caller_without_admin_group_is_denied_admin_service if {
	not authz.allow with input as {"caller": caller, "request": admin_rpc}
		with authz.admin_services as admin_services
	authz.rule == "default-deny" with input as {"caller": caller, "request": admin_rpc}
		with authz.admin_services as admin_services
}

test_admin_can_call_admin_service if {
	authz.allow with input as {"caller": admin, "request": admin_rpc}
		with authz.admin_services as admin_services
	authz.rule == "admin" with input as {"caller": admin, "request": admin_rpc}
		with authz.admin_services as admin_services
}

test_caller_without_groups_is_denied_admin_service if {
	no_groups := object.remove(caller, ["groups"])
	not authz.allow with input as {"caller": no_groups, "request": admin_rpc}
		with authz.admin_services as admin_services
}

test_no_caller_is_denied if {
	not authz.allow with input as {"request": read}
	authz.rule == "default-deny" with input as {"request": read}
}

test_no_admin_services_by_default if {
	count(authz.admin_services) == 0
}
