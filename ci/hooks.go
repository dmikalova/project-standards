package ci

// Hooks checks that the git hooks are installed and can run.
// The lefthook hooks make every commit run ci:check and the commit message
// lint, and they need lefthook on PATH. It never writes; ci:fix installs the
// hooks. It passes in CI and in a project without a lefthook config.
func Hooks() error {
	return shared.Hooks()
}
