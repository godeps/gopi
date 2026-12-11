package tools

import (
	"github.com/godeps/gopi/internal/mcp"
	"github.com/godeps/gopi/internal/tools/bashtool"
	"github.com/godeps/gopi/internal/tools/edittool"
	"github.com/godeps/gopi/internal/tools/findtool"
	"github.com/godeps/gopi/internal/tools/greptool"
	"github.com/godeps/gopi/internal/tools/lstool"
	"github.com/godeps/gopi/internal/tools/readtool"
	"github.com/godeps/gopi/internal/tools/tooldef"
	"github.com/godeps/gopi/internal/tools/writetool"
)

// DefaultTools returns the built-in agent tool set. mcpPool wires ls/read/write
// to resolve mcp:// URLs; skillPaths supplies the roots for skills:// reads.
func DefaultTools(mcpPool *mcp.Pool, skillPaths ...string) []tooldef.Tool {
	return []tooldef.Tool{
		readtool.ReadTool(mcpPool, skillPaths...),
		greptool.GrepTool(),
		findtool.FindTool(),
		lstool.LsTool(mcpPool),
		edittool.EditTool(),
		bashtool.BashTool(),
		writetool.WriteTool(mcpPool),
	}
}

// ReadonlyTools returns exploration tools without write/edit.
// Bash remains registered; pair with ModeReadonly (and typically
// ChildPolicy) so write/edit stay denied while non-deny bash is allowed.
func ReadonlyTools(mcpPool *mcp.Pool, skillPaths ...string) []tooldef.Tool {
	return []tooldef.Tool{
		bashtool.BashTool(),
		readtool.ReadTool(mcpPool, skillPaths...),
		greptool.GrepTool(),
		lstool.LsTool(mcpPool),
		findtool.FindTool(),
	}
}
