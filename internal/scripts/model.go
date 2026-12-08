// Package scripts описывает реестр скриптов и их запуски.
package scripts

import "time"

// Kind — способ задания команды. Единственное значение — KindPath:
// скрипт всегда является исполняемым файлом в папке скриптов.
type Kind string

const (
	// KindPath — исполняемый файл на хосте.
	KindPath Kind = "path"
)

// Script — запись реестра.
type Script struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Kind           Kind      `json:"kind"`
	Path           string    `json:"path"`
	Args           []string  `json:"args"`
	TimeoutSec     int       `json:"timeoutSec"`
	RequireConfirm bool      `json:"requireConfirm"`
	Dangerous      bool      `json:"dangerous"`
	Notify         bool      `json:"notify"`
	Group          string    `json:"group"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
}

// Статусы запуска.
const (
	// StatusRunning — запуск выполняется.
	StatusRunning = "running"
	// StatusSuccess — запуск завершился с кодом 0.
	StatusSuccess = "success"
	// StatusFailed — запуск завершился с ошибкой.
	StatusFailed = "failed"
	// StatusTimeout — запуск прерван по таймауту.
	StatusTimeout = "timeout"
	// StatusCanceled — запуск отменён пользователем.
	StatusCanceled = "canceled"
)

// Run — результат одного запуска.
type Run struct {
	ID         int64     `json:"id"`
	ScriptID   int64     `json:"scriptId"`
	Status     string    `json:"status"`
	ExitCode   int       `json:"exitCode"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
	// LogPath — файл лога на сервере; наружу не отдаётся, клиент читает его
	// через GET /api/runs/{id}/log.
	LogPath string `json:"-"`
	Device  string `json:"device"`
	// IP — адрес инициатора для аудита. В API не сериализуется (json:"-"):
	// история запусков отдаёт только устройство, адрес остаётся в базе.
	IP string `json:"-"`
}
