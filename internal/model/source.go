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
	SourceDiscovery      Source = "discovery"
)
