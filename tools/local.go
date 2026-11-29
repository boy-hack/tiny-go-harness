package tools

// Local returns the standard workspace tools in a stable registration order.
func Local(workDir string) []BaseTool {
	return []BaseTool{
		NewReadFileTool(workDir),
		NewWriteFileTool(workDir),
		NewEditFileTool(workDir),
		NewBashTool(workDir),
		NewGrepTool(workDir),
		NewGlobTool(workDir),
		NewLsTool(workDir),
	}
}
