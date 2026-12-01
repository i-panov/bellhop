package httpapi_test

import (
	"path/filepath"
	"testing"

	"bellhop/internal/httpapi"
	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store/storetest"
)

// testDeps возвращает Deps с временной базой и обязательными зависимостями
// скриптов: тесты, не проверяющие их, всё равно обязаны их передать.
func testDeps(t *testing.T) httpapi.Deps {
	t.Helper()

	return httpapi.Deps{
		Version:  "test-1",
		Broker:   httpapi.NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  stubRollups{},
		Auth:     &stubAuth{},
		Store:    storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db")),
		Registry: scripts.NewRegistry([]string{t.TempDir()}),
		Runner:   scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()}),
	}
}
