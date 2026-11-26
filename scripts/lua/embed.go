// Package lua embeds atomic Redis Lua scripts used by ratelimit and quota subsystems.
package lua

import "embed"

// Scripts holds all embedded Redis Lua scripts.
//
//go:embed *.lua
var Scripts embed.FS
