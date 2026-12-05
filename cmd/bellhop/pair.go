package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/skip2/go-qrcode"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/store"
)

// pairLink собирает ссылку пейринга. Токен идёт во фрагменте URL, поэтому не
// попадает ни в логи прокси, ни в Referer.
func pairLink(publicURL, token string) string {
	return strings.TrimSuffix(publicURL, "/") + "/pair#t=" + token
}

// runPair создаёт одноразовый токен, печатает QR-код и ссылку пейринга.
// Команда работает с боевой базой из cfg.DataDir: сервер увидит токен,
// созданный отдельным процессом.
func runPair(ctx context.Context, out io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := os.MkdirAll(cfg.DataDir, dataDirMode); err != nil {
		return fmt.Errorf("data dir %q: %w", cfg.DataDir, err)
	}
	if err := ensurePrivateDir(cfg.DataDir); err != nil {
		return err
	}
	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, "bellhop.db"))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	//nolint:errcheck // закрытие базы в конце одноразовой команды не влияет на результат
	defer st.Close()

	mgr := auth.NewManager(st, cfg, nil)
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		return fmt.Errorf("pair token: %w", err)
	}
	link := pairLink(cfg.PublicURL, token)
	code, err := qrcode.New(link, qrcode.Medium)
	if err != nil {
		return fmt.Errorf("qr code: %w", err)
	}
	if _, err := fmt.Fprintf(out, "%s\n%s\n", code.ToSmallString(false), link); err != nil {
		return fmt.Errorf("write pair code: %w", err)
	}

	return nil
}
