package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// TestRunsResponsesOmitIP проверяет решение B5: поле ip не сериализуется в
// ответах GET /api/runs*, а в базе для аудита оно по-прежнему хранится.
func TestRunsResponsesOmitIP(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "NoIP")
	runID := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, runID)
	waitRunFree(t, srv, script.ID)

	// Аудит: адрес инициатора по-прежнему лежит в базе.
	stored, err := st.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if stored.IP == "" {
		t.Error("stored run IP is empty, want the client address kept for audit")
	}

	handler := srv.Handler()
	for _, path := range []string{
		"/api/runs?limit=50",
		"/api/runs/" + strconv.FormatInt(runID, 10),
	} {
		rec := doScriptRequest(t, handler, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200: %s", path, rec.Code, rec.Body)
		}
		// Проверяется сырой JSON, а не структура: json:"-" молча обнуляет
		// поле, и в декодированной структуре отсутствие ключа не видно.
		if strings.Contains(rec.Body.String(), `"ip"`) {
			t.Errorf("GET %s leaks ip: %s", path, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"device"`) {
			t.Errorf("GET %s lost device: %s", path, rec.Body)
		}
	}
}
