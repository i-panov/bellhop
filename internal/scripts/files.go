package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File — исполняемый файл, доступный для выбора в панели.
type File struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Target     string    `json:"target,omitempty"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// FileList — содержимое папки скриптов для UI.
type FileList struct {
	Dir   string `json:"dir"`
	Files []File `json:"files"`
}

// ListFiles перечисляет исполняемые непустые файлы прямо в папке скриптов.
// Подпапки и симлинки на каталоги пропускаются; симлинк на обычный
// исполняемый файл разрешён, даже если цель лежит вне папки.
func (r *Registry) ListFiles() (FileList, error) {
	if r.dir == "" {
		return FileList{}, &ValidationError{Message: "Не настроена папка скриптов (BELLHOP_SCRIPTS_DIR)"}
	}

	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return FileList{}, fmt.Errorf("read scripts dir %q: %w", r.dir, err)
	}

	files := make([]File, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}

		path := filepath.Join(r.dir, name)
		info, err := os.Stat(path) // следует по симлинку
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() || info.Size() == 0 || info.Mode().Perm()&0o111 == 0 {
			continue
		}

		item := File{
			Name:       name,
			Path:       path,
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC(),
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if target, readErr := os.Readlink(path); readErr == nil {
				item.Target = target
			}
		}
		files = append(files, item)
	}

	sort.Slice(files, func(left, right int) bool {
		return files[left].Name < files[right].Name
	})

	return FileList{Dir: r.dir, Files: files}, nil
}
