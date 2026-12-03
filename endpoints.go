package main

import "net/url"

// Every upstream ZimaOS path the server talks to lives here, so that the live
// contract check (contract_test.go) and the call sites cannot drift apart.
const (
	pathLogin       = "/v1/users/login"
	pathHardware    = "/v1/sys/hardware"
	pathUtilization = "/v1/sys/utilization"
	pathDisk        = "/v2/local_storage/disk"
	pathStorage     = "/v2/local_storage/storage"
	pathRaid        = "/v2/local_storage/raid"
	pathAppgrid     = "/v2/app_management/web/appgrid"
	pathStoreApps   = "/v2/app_management/apps"
	pathCompose     = "/v2/app_management/compose"
)

var versionCandidates = []string{"/v2/zimaos/zimaos/version", "/v1/sys/version", "/v1/sys/version/current", "/v2/zimaos/info"}

func pathStoreCompose(id string) string { return pathStoreApps + "/" + url.PathEscape(id) + "/compose" }
func pathComposeApp(name string) string { return pathCompose + "/" + name }
func pathComposeStatus(name string) string {
	return pathComposeApp(name) + "/status"
}
