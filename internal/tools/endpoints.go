package tools

import (
	"net/url"
	"strconv"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

// Every upstream ZimaOS path the server talks to lives here, so that the live
// contract check (contract_test.go) and the call sites cannot drift apart.
const (
	pathLogin       = zimaos.PathLogin
	pathHardware    = "/v1/sys/hardware"
	pathUtilization = "/v1/sys/utilization"
	pathDisk        = "/v2/local_storage/disk"
	pathStorage     = "/v2/local_storage/storage"
	pathRaid        = "/v2/local_storage/raid"
	pathMount       = "/v2/local_storage/mount"
	pathAppgrid     = "/v2/app_management/web/appgrid"
	pathStoreApps   = "/v2/app_management/apps"
	pathUpgradable  = "/v2/app_management/apps/upgradable"
	pathCompose     = "/v2/app_management/compose"
	pathCategories  = "/v2/app_management/categories"
)

var versionCandidates = []string{"/v2/zimaos/zimaos/version", "/v1/sys/version", "/v1/sys/version/current", "/v2/zimaos/info"}

func pathStoreCompose(id string) string { return pathStoreApps + "/" + url.PathEscape(id) + "/compose" }
func pathStoreApp(id string) string     { return pathStoreApps + "/" + url.PathEscape(id) }
func pathComposeApp(name string) string { return pathCompose + "/" + name }
func pathComposeContainers(name string) string {
	return pathComposeApp(name) + "/containers"
}
func pathComposeStatus(name string) string {
	return pathComposeApp(name) + "/status"
}
func pathComposeLogs(name string, lines int) string {
	return pathComposeApp(name) + "/logs?lines=" + strconv.Itoa(lines)
}

// contractStoreApp is the store app whose compose is recorded by the live contract
// check. Jellyfin is an official, long-lived app in the box's store, so a removal
// would be a real API/store change rather than catalogue churn.
const contractStoreApp = "jellyfin"

// contractLogsApp is the installed app whose logs the live contract check reads.
const contractLogsApp = "zimaos-mcp"

// contractRead is one GET covered by the live contract check (just contract).
// Required lists dotted paths that must resolve in the response ("[]" = every array
// element), taken from what our parsers read. An empty Path with no AppPath is the
// version probe. AppPath builds the path for one installed app, named by the first
// appgrid entry, so its read must come after appgrid.
var upgradableFields = []string{"store_app_id", "title", "status", "type", "current_version", "target_version"}

type contractRead struct {
	Key, Path, Accept string
	AppPath           func(app string) string
	Required          []string
	// OwnTool marks a path that only a dedicated, argument-validating tool reads, so the
	// raw-GET path guard does not apply to it.
	OwnTool bool
}

var contractReads = []contractRead{
	{Key: "hardware", Path: pathHardware, Required: []string{"data"}},
	{Key: "utilization", Path: pathUtilization, Required: []string{"data"}},
	{Key: "disk", Path: pathDisk, Required: []string{"data"}},
	{Key: "storage", Path: pathStorage, Required: []string{"data"}},
	{Key: "raid", Path: pathRaid, Required: []string{"data"}},
	{Key: "mount", Path: pathMount, Required: []string{"data[].mount_point", "data[].fstype"}},
	{Key: "appgrid", Path: pathAppgrid, Required: []string{"data[].name", "data[].status"}},
	{Key: "app_containers", AppPath: pathComposeContainers, Required: []string{"data.containers"}},
	{Key: "upgradable", Path: pathUpgradable, Required: []string{"data[].store_app_id", "data[].target_version"}},
	{Key: "store_apps", Path: pathStoreApps, Required: []string{"data.list[].store_app_id"}},
	{Key: "store_categories", Path: pathCategories, Required: []string{"data[].id", "data[].name", "data[].count"}},
	{Key: "store_app", Path: pathStoreApp(contractStoreApp), Required: []string{"data.store_app_id", "data.title", "data.apps"}},
	{Key: "store_compose", Path: pathStoreCompose(contractStoreApp), Accept: "application/yaml", Required: []string{"services"}},
	{Key: "app_compose", Path: pathComposeApp(contractLogsApp), Accept: "application/yaml", Required: []string{"services"}, OwnTool: true},
	{Key: "app_logs", Path: pathComposeLogs(contractLogsApp, 5), Required: []string{"data"}, OwnTool: true},
	{Key: "version"},
}
