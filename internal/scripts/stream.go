package scripts

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// scanBufferInit — размер буфера чтения вывода.
	scanBufferInit = 64 << 10
	// defaultMaxLineBytes — предельная длина одной строки вывода: 8 МиБ.
	// Более длинная строка обрезается, а не роняет запуск.
	defaultMaxLineBytes = 8 << 20
	// lineTruncatedSuffix — маркер, который дописывается к обрезанной строке.
	lineTruncatedSuffix = "… (truncated)"
	// logTruncatedMarker — маркер, который пишется один раз после достижения LogMax.
	logTruncatedMarker = "--- log truncated ---\n"
)

// logSink пишет строки лога, не превышая лимит, и запоминает первую ошибку записи.
type logSink struct {
	writer    io.Writer
	limit     int64
	written   int64
	truncated bool
	err       error
}

// writeLine пишет строку, пока объём лога меньше лимита; после этого один раз
// появляется маркер обрезки, а дальнейшие строки в лог не попадают.
func (sink *logSink) writeLine(line string) {
	if sink.err != nil {
		return
	}

	text := line + "\n"
	// Строка пишется целиком или не пишется вовсе: лог не должен превышать
	// LogMax даже на одну длинную строку (раньше переполнение было возможно).
	if sink.written+int64(len(text)) > sink.limit {
		sink.markTruncated()

		return
	}

	count, err := io.WriteString(sink.writer, text)
	sink.written += int64(count)

	if err != nil {
		sink.err = fmt.Errorf("write log: %w", err)
	}
}

// markTruncated пишет маркер обрезки ровно один раз.
func (sink *logSink) markTruncated() {
	if sink.truncated {
		return
	}

	sink.truncated = true

	if _, err := io.WriteString(sink.writer, logTruncatedMarker); err != nil {
		sink.err = fmt.Errorf("write log marker: %w", err)
	}
}

// streamOutput читает объединённый вывод построчно, отдаёт каждую строку в
// onLine и складывает её в лог. Строка длиннее maxBytes обрезается с маркером
// и не меняет статус запуска: длинный вывод одного процесса не должен
// превращаться в failed.
func streamOutput(reader io.Reader, sink *logSink, maxBytes int, onLine func(string)) error {
	if reader == nil {
		return nil
	}

	buffered := bufio.NewReaderSize(reader, scanBufferInit)
	for {
		line, err := readOutputLine(buffered, maxBytes)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read script output: %w", err)
		}
		sink.writeLine(line)

		if onLine != nil {
			onLine(line)
		}
	}

	return sink.err
}

// readOutputLine читает строку до перевода строки, не позволяя буферу вырасти
// больше maxBytes. Остаток слишком длинной строки выбрасывается до \n, а к
// результату дописывается маркер обрезки. io.EOF без данных означает конец
// вывода; последняя строка без \n тоже отдаётся.
func readOutputLine(reader *bufio.Reader, maxBytes int) (string, error) {
	var (
		line      []byte
		truncated bool
	)
	for {
		fragment, err := reader.ReadSlice('\n')
		content := fragment
		if err == nil && len(content) > 0 {
			// ReadSlice с err == nil всегда заканчивается разделителем.
			content = content[:len(content)-1]
		}
		if len(content) > 0 && !truncated {
			room := maxBytes - len(line)
			if len(content) <= room {
				line = append(line, content...)
			} else {
				line = append(line, content[:max(room, 0)]...)
				truncated = true
			}
		}
		switch {
		case err == nil:
			return finishLine(line, truncated), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 && !truncated {
				return "", io.EOF
			}

			return finishLine(line, truncated), nil
		default:
			return "", err
		}
	}
}

// finishLine убирает перевод строки и возвращенный кареткой \r, а обрезанной
// строке дописывает маркер.
func finishLine(raw []byte, truncated bool) string {
	line := strings.TrimSuffix(string(raw), "\r")
	if truncated {
		line += lineTruncatedSuffix
	}

	return line
}
