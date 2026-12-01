package scripts

import (
	"slices"
	"strings"
)

const (
	// redactedValue — маркер, которым заменяются секретные значения.
	redactedValue = "***"
	// redactMinLength — минимальная длина маскируемого значения. Короткие
	// значения (например, «1», «on», «ru») слишком часто встречаются в
	// обычном выводе: их маскировка давала бы шум вместо защиты.
	redactMinLength = 4
)

// redactor заменяет значения секретов из env-файла маркером ***. Значения
// короче redactMinLength не маскируются намеренно (см. комментарий константы).
type redactor struct {
	values []string
}

// newRedactor собирает маскировщик из значений env-файла. Длинные значения
// идут первыми, чтобы короткое значение не разрезало длинное на части.
func newRedactor(values []string) *redactor {
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if len(value) >= redactMinLength {
			filtered = append(filtered, value)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	slices.SortFunc(filtered, func(left, right string) int {
		return len(right) - len(left)
	})

	return &redactor{values: filtered}
}

// newEnvFileRedactor собирает маскировщик из значений env-файла скрипта.
// Нечитаемый файл даёт nil: запуск всё равно не стартует, и ошибку сообщит
// исполнитель.
func newEnvFileRedactor(path string) *redactor {
	entries, err := parseEnvFile(path)
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		values = append(values, entry.Value)
	}

	return newRedactor(values)
}

// redact заменяет все вхождения секретных значений в строке. Nil-получатель
// возвращает строку как есть: у скрипта без env-файла маскировщика нет.
func (r *redactor) redact(line string) string {
	if r == nil {
		return line
	}
	for _, value := range r.values {
		line = strings.ReplaceAll(line, value, redactedValue)
	}

	return line
}
