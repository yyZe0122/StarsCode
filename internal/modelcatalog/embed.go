package modelcatalog

import _ "embed"

//go:embed data/models.json
var embeddedModels []byte

//go:embed data/services.json
var embeddedServices []byte
