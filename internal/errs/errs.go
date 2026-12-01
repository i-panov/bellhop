// Package errs содержит sentinel-ошибки, общие для слоёв приложения.
package errs

import "errors"

var (
	// ErrNotFound — запись отсутствует.
	ErrNotFound = errors.New("not found")
	// ErrConflict — запись уже существует или занята.
	ErrConflict = errors.New("conflict")
	// ErrForbidden — действие запрещено правилами.
	ErrForbidden = errors.New("forbidden")
	// ErrUnauthorized — сессия отсутствует или истекла.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrInvalid — входные данные не проходят проверку.
	ErrInvalid = errors.New("invalid input")
)
