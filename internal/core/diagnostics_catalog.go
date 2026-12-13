package core

import (
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

func (c *Core) recordCatalogInit(status modelcatalog.CacheStatus, count int) {
	level, result := diagnostics.Warn, diagnostics.Failed
	var attrs diagnostics.Attrs
	switch status {
	case modelcatalog.CacheMissing:
		// The embedded default is normal. Only a parsed cache has a count.
		level, result = diagnostics.Info, diagnostics.OK
	case modelcatalog.CacheHit:
		level, result = diagnostics.Info, diagnostics.OK
		attrs.Count = new(int64(count))
	case modelcatalog.CacheTooSmall:
		result = diagnostics.CatalogTooSmall
		attrs.Count = new(int64(count))
	case modelcatalog.CacheInvalid:
		result = diagnostics.CacheInvalid
	}
	c.recordDiagnostic(level, diagnostics.CatalogInit, result, diagnostics.Fields{Attrs: attrs})
}
