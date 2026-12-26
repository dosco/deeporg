package core

// SchemaCache stores the engine's schema discovery results. It is optional.
type SchemaCache interface {
	Get(key string) ([]byte, error)
	Put(key string, data []byte) error
	Exists(key string) (bool, error)
}
