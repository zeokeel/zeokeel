// Port of DSH packages/experimental/liveshare/src/host/viewer-capability-types.ts.
//
// The shareable endpoint catalog and the owner's per-plugin policies. The wire
// types live in share-api-types; this module gives the Host its names for them.

package liveshare

// ShareablePluginCatalog is one plugin's shareable Remote methods.
type ShareablePluginCatalog = ShareCapabilityGroup

// ViewerPluginPolicyRef is one share's exposure for one plugin.
type ViewerPluginPolicyRef = ViewerPluginPolicy
