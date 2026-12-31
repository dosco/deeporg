// Package hostedemu keeps the integration harness on the shared simulator runtime.
package hostedemu

import shared "github.com/dosco/graphjin/hostedemu"

type (
	Config              = shared.Config
	Adapter             = shared.Adapter
	Session             = shared.Session
	Rows                = shared.Rows
	CatalogMutator      = shared.CatalogMutator
	DiscoveryConfigurer = shared.DiscoveryConfigurer
	MetadataRefresher   = shared.MetadataRefresher
	QueryIDTracker      = shared.QueryIDTracker
)

const (
	BackendCapture             = shared.BackendCapture
	BackendDuckDB              = shared.BackendDuckDB
	FallbackPlaceholderOnError = shared.FallbackPlaceholderOnError
	FallbackStrict             = shared.FallbackStrict
	DiscoveryInformationSchema = shared.DiscoveryInformationSchema
	DiscoveryShow              = shared.DiscoveryShow
)

var (
	IndexSQLFunction   = shared.IndexSQLFunction
	NewConnector       = shared.NewConnector
	CapturePath        = shared.CapturePath
	NewRows            = shared.NewRows
	NormalizeSQL       = shared.NormalizeSQL
	NamedValues        = shared.NamedValues
	NormalizeBackend   = shared.NormalizeBackend
	NormalizeFallback  = shared.NormalizeFallback
	NormalizeDiscovery = shared.NormalizeDiscovery
)
