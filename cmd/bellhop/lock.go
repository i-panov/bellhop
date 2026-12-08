package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// instanceLockFile — файл блокировки каталога данных.
	instanceLockFile = "bellhop.lock"
	// lockFileMode — права файла блокировки: доступ только владельцу.
	lockFileMode os.FileMode = 0o600
)

// errAnotherInstance — второй процесс на том же каталоге данных. Ошибка
// публичная: runServe печатает её как есть.
var errAnotherInstance = errors.New("another bellhop instance is running")

// acquireInstanceLock берёт эксклюзивную неблокирующую flock на
// <DataDir>/bellhop.lock. Блокировка живёт, пока открыт файл, и снимается
// ядром при завершении процесса, поэтому не оставляет «вечных» замков.
func acquireInstanceLock(dataDir string) (*os.File, error) {
	path := filepath.Join(dataDir, instanceLockFile)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockFileMode) //nolint:gosec // путь из настроенного каталога данных.
	if err != nil {
		return nil, fmt.Errorf("open instance lock %q: %w", path, err)
	}
	// OpenFile не меняет права существующего файла, а каталог данных могли
	// предсоздать с широкими правами — приводим к 0600, как ensurePrivateDir
	// и secureDatabaseFiles (секретов в файле нет, но лишний доступ ни к чему).
	info, statErr := file.Stat()
	if statErr != nil {
		closeErr := file.Close()

		return nil, errors.Join(fmt.Errorf("stat instance lock %q: %w", path, statErr), closeErr)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := file.Chmod(lockFileMode); err != nil {
			closeErr := file.Close()

			return nil, errors.Join(fmt.Errorf("chmod instance lock %q: %w", path, err), closeErr)
		}
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if closeErr != nil {
				return nil, errors.Join(errAnotherInstance, closeErr)
			}

			return nil, errAnotherInstance
		}

		return nil, errors.Join(fmt.Errorf("lock %q: %w", path, err), closeErr)
	}

	return file, nil
}

// releaseInstanceLock снимает блокировку и закрывает файл. nil допустим:
// приложение без блокировки закрывается так же, как с ней.
func releaseInstanceLock(file *os.File) error {
	if file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	closeErr := file.Close()
	if unlockErr != nil {
		unlockErr = fmt.Errorf("unlock instance: %w", unlockErr)
	}

	return errors.Join(unlockErr, closeErr)
}
