// Package mergeassets exposes the same Python merge rules used by the server.
// Keep the list explicit so server configuration and database code never ship.
package mergeassets

import "embed"

//go:embed app/__init__.py app/compat.py app/delta.py app/merge_engine.py app/local_fusion.py
//go:embed app/native.py app/native_probe.py app/native_history.py app/native_learning.py
//go:embed app/learning_archive.py
//go:embed app/node_markdown.py app/node_compat.py app/node_presets.json app/node_presets_0_6.json
var Files embed.FS
