package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/hashicorp/go-envparse"
)

const (
	// envFileName — файл, который подхватывается рядом с исполняемым файлом.
	envFileName = ".env"
	// systemEnvFile — штатный конфиг установки; его же читает systemd.
	systemEnvFile = "/etc/bellhop/bellhop.env"
)

var (
	// errEnvFileEmpty — флаг --env-file передан без пути.
	errEnvFileEmpty = errors.New("--env-file needs a non-empty path")
)

// resolveEnvFile загружает явно указанный файл или ищет конфиг сам: сначала
// .env рядом с исполняемым файлом (portable/дев-сборка), затем штатный
// /etc/bellhop/bellhop.env (обычная установка). Используется первый найденный
// безопасный файл. Возвращает путь загруженного файла ("" — файлов не было).
// Уже заданные переменные окружения не перезаписываются: значения systemd
// (EnvironmentFile) и shell имеют приоритет над файлом.
func resolveEnvFile(explicit string) (string, error) {
	if explicit != "" {
		if err := applyEnvFile(explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}

	for _, path := range []string{envFileBesideExecutable(), systemEnvFile} {
		loaded, err := applyEnvFileIfExists(path)
		if err != nil {
			return "", err
		}
		if loaded {
			return path, nil
		}
	}

	return "", nil
}

// applyEnvFileIfExists загружает неявно найденный файл, если он существует и
// безопасен. Отсутствие, нечитаемость и небезопасные права — не ошибка:
// под systemd переменные уже заданы, а дев-запуску хватает окружения.
func applyEnvFileIfExists(path string) (bool, error) {
	if path == "" {
		return false, nil
	}

	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() || !trustedEnvFile(info) {
		// Молчаливое игнорирование выглядело бы как «конфиг не применился».
		fmt.Fprintf(os.Stderr, "bellhop: ignore env file %s: owner or permissions are not trusted\n", path)

		return false, nil
	}

	if err := applyEnvFile(path); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return false, nil
		}
		return false, err
	}

	return true, nil
}

// trustedEnvFile проверяет, что неявный env-файл не подменит конфигурацию
// root-процесса: владелец — текущий euid, запись группе и остальным запрещена.
func trustedEnvFile(info fs.FileInfo) bool {
	if info.Mode().Perm()&0o022 != 0 {
		return false
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}

	euid := os.Geteuid()
	if euid < 0 {
		return false
	}
	return uint64(stat.Uid) == uint64(euid)
}

// envFileBesideExecutable возвращает путь .env рядом с бинарником или "",
// если путь к исполняемому файлу определить не удалось.
func envFileBesideExecutable() string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	return envFileNear(executable)
}

// envFileNear возвращает путь .env в каталоге исполняемого файла.
func envFileNear(executable string) string {
	return filepath.Join(filepath.Dir(executable), envFileName)
}

// applyEnvFile читает env-файл через go-envparse (кавычки, JSON-escapes,
// комментарии; без подстановки переменных) и выставляет значения, которых ещё
// нет в окружении. Повторные ключи в файле работают как last-wins.
func applyEnvFile(path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // путь задаёт оператор: флаг --env-file или раскладка установки.
	if err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	values, err := envparse.Parse(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	for name, value := range values {
		if _, exists := os.LookupEnv(name); exists {
			continue
		}
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("set env variable %s: %w", name, err)
		}
	}

	return nil
}
