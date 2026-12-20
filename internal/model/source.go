package model

// Source identifies an evidence source so reads can be tracked individually.
type Source string

// The evidence sources a snapshot reads and tracks independently.
const (
	SourceTargets        Source = "targets"
	SourceAPIServices    Source = "apiservices"
	SourceCRDs           Source = "crds"
	SourceWebhooks       Source = "webhooks"
	SourceEndpointSlices Source = "endpointslices"
	SourceServices       Source = "services"
	SourceWorkloads      Source = "workloads" // the Deployments, StatefulSets and DaemonSets --owner names
	SourceDiscovery      Source = "discovery"
)
