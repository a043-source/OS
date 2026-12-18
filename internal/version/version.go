// Package version holds build identity for OldPC2Cloud.
package version

// Version is the OldPC2Cloud application version. It can be overridden at
// build time with -ldflags "-X oldpc2cloud/internal/version.Version=x.y.z".
var Version = "0.1.0"

// MinStoreSchema is the highest module repository schema this build understands.
const MinStoreSchema = 1

// MinModuleSchema is the highest module manifest schema this build understands.
const MinModuleSchema = 1
