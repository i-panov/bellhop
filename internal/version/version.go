// Package version хранит версию сборки, подставляемую линкером.
package version

// Version и Commit переопределяются через -ldflags при сборке.
var (
	Version = "dev"
	Commit  = "none"
)

// Info возвращает строку версии для команды bellhop version и /api/health.
// Если Commit пуст, возвращается только Version.
func Info() string {
	if Commit == "" {
		return Version
	}
	return Version + "+" + Commit
}
