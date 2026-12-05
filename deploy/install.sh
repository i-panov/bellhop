#!/usr/bin/env bash
#
# install.sh — установка Bellhop на хост под systemd.
#
#   sudo ./deploy/install.sh                       # бинарник ./bin/bellhop
#   sudo ./deploy/install.sh path/to/bellhop       # другой бинарник
#   sudo ./deploy/install.sh --uninstall           # снять unit и бинарник
#   sudo ./deploy/install.sh --uninstall --purge   # плюс /etc/bellhop и /var/lib/bellhop
#
# Флаги: --uninstall, --purge, --no-systemd, --help.
#
# Скрипт идемпотентен: повторный запуск обновляет бинарник и unit, но не
# трогает /etc/bellhop/bellhop.env и /var/lib/bellhop (это данные и ручные
# настройки). Если сервис уже запущен — он перезапускается на новом бинарнике.
#
# ROOT_PREFIX (по умолчанию пусто) приписывается ко всем абсолютным путям,
# чтобы проверить раскладку без root и без systemd:
#
#   ROOT_PREFIX=$(mktemp -d) bash deploy/install.sh --no-systemd
#
set -euo pipefail

PROG="$(basename -- "$0")"
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

ROOT_PREFIX="${ROOT_PREFIX:-}"
case "${NO_SYSTEMD:-0}" in
1 | true | yes | on) NO_SYSTEMD=1 ;;
*) NO_SYSTEMD=0 ;;
esac
UNINSTALL=0
PURGE=0
NO_RESTART=0
BIN_SRC="./bin/bellhop"

say() { printf '  %s\n' "$*"; }
warn() { printf 'ВНИМАНИЕ: %s\n' "$*" >&2; }
die() {
	printf 'ОШИБКА: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
Установка Bellhop на хост под systemd.

Использование:
  sudo $PROG [<бинарник>] [флаги]

Аргументы:
  <бинарник>      путь к собранному бинарнику (по умолчанию ./bin/bellhop)

Флаги:
  --uninstall     остановить и отключить сервис, удалить unit и бинарник;
                  /etc/bellhop и /var/lib/bellhop при этом сохраняются
  --purge         только вместе с --uninstall: удалить ещё и /etc/bellhop,
                  /var/lib/bellhop (необратимо, вместе с базой и логами)
  --no-systemd    не вызывать systemctl; unit всё равно ставится на место
  --no-restart    не перезапускать активный сервис (перезапуск отложен)
  -h, --help      эта справка

Переменные окружения:
  ROOT_PREFIX     префикс для всех абсолютных путей (проверка без root):
                  ROOT_PREFIX=\$(mktemp -d) bash deploy/install.sh --no-systemd
  NO_SYSTEMD=1    то же, что --no-systemd

Что ставится:
  /usr/local/bin/bellhop                    0755
  /etc/bellhop                              0755
  /etc/bellhop/bellhop.env                  0600 (только если файла нет)
  /var/lib/bellhop                          0700
  /etc/systemd/system/bellhop.service       0644
EOF
}

while (( $# > 0 )); do
	case "$1" in
	--uninstall) UNINSTALL=1 ;;
	--purge) PURGE=1 ;;
	--no-systemd) NO_SYSTEMD=1 ;;
	--no-restart) NO_RESTART=1 ;;
	-h | --help)
		usage
		exit 0
		;;
	-*) die "неизвестный флаг: $1 (см. --help)" ;;
	*) BIN_SRC="$1" ;;
	esac
	shift
done

if (( PURGE == 1 && UNINSTALL == 0 )); then
	die "--purge работает только вместе с --uninstall"
fi

if [[ -n "$ROOT_PREFIX" ]]; then
	[[ "$ROOT_PREFIX" == /* ]] || die "ROOT_PREFIX должен быть абсолютным путём, получено: $ROOT_PREFIX"
	while [[ ${#ROOT_PREFIX} -gt 1 && "$ROOT_PREFIX" == */ ]]; do
		ROOT_PREFIX="${ROOT_PREFIX%/}"
	done
	[[ "$ROOT_PREFIX" == "/" ]] && die "ROOT_PREFIX=/ не поддерживается: это не тестовый префикс"
	mkdir -p -- "$ROOT_PREFIX"
fi

if [[ -z "$ROOT_PREFIX" ]] && (( EUID != 0 )); then
	die "нужен root: sudo $PROG (для проверки без root задайте ROOT_PREFIX и --no-systemd)"
fi

# rooted <абсолютный путь> — путь с тестовым префиксом (или без него).
rooted() { printf '%s%s' "$ROOT_PREFIX" "$1"; }

BIN_DEST="$(rooted /usr/local/bin/bellhop)"
UNIT_DEST="$(rooted /etc/systemd/system/bellhop.service)"
CONF_DIR="$(rooted /etc/bellhop)"
ENV_DEST="$CONF_DIR/bellhop.env"
DATA_DIR="$(rooted /var/lib/bellhop)"

have_systemd() { (( NO_SYSTEMD == 0 )) && command -v systemctl >/dev/null 2>&1; }

# Удаление каталога с защитой от пустого/относительного пути.
remove_tree() {
	local dir="$1"
	[[ "$dir" == /* && "$dir" != "/" ]] || die "отказ удалять каталог: $dir"
	if [[ -d "$dir" ]]; then
		rm -rf -- "$dir"
		say "удалён $dir"
	else
		say "$dir отсутствует"
	fi
}

install_tree() {
	(( EUID == 0 )) || [[ -n "$ROOT_PREFIX" ]] || die "нужен root"

	[[ -f "$BIN_SRC" ]] || die "бинарник $BIN_SRC не найден: сначала make build"
	[[ -x "$BIN_SRC" ]] || die "бинарник $BIN_SRC не исполняемый: chmod +x"
	command -v install >/dev/null 2>&1 || die "нет утилиты install (пакет coreutils)"
	[[ -f "$SCRIPT_DIR/bellhop.service" ]] || die "нет $SCRIPT_DIR/bellhop.service"
	[[ -f "$SCRIPT_DIR/bellhop.env.example" ]] || die "нет $SCRIPT_DIR/bellhop.env.example"

	printf '==> бинарник\n'
	install -Dm755 "$BIN_SRC" "$BIN_DEST"
	say "$BIN_DEST (0755)"

	printf '==> каталоги\n'
	install -d -m 0755 "$CONF_DIR"
	install -d -m 0700 "$DATA_DIR"
	say "$CONF_DIR (0755)"
	say "$DATA_DIR (0700)"

	printf '==> конфигурация\n'
	if [[ -e "$ENV_DEST" ]]; then
		say "$ENV_DEST уже есть — не трогаю (правка вручную)"
	else
		install -m 0600 "$SCRIPT_DIR/bellhop.env.example" "$ENV_DEST"
		say "$ENV_DEST (0600) — скопирован из примера"
		warn "впишите реальный домен в BELLHOP_PUBLIC_URL: сейчас там bellhop.example.com"
	fi
	if grep -q 'bellhop\.example\.com' "$ENV_DEST" 2>/dev/null; then
		warn "BELLHOP_PUBLIC_URL всё ещё указывает на bellhop.example.com — сервис не пройдёт валидацию конфига"
	fi

	printf '==> unit systemd\n'
	install -Dm644 "$SCRIPT_DIR/bellhop.service" "$UNIT_DEST"
	say "$UNIT_DEST (0644)"

	if (( NO_SYSTEMD == 1 )); then
		warn "--no-systemd: systemctl не вызывался, unit лежит на месте, но не применён"
	elif ! command -v systemctl >/dev/null 2>&1; then
		warn "systemctl не найден: unit установлен, но не применён"
	else
		printf '==> systemd\n'
		systemctl daemon-reload || warn "systemctl daemon-reload не удался"
		if systemctl is-active --quiet bellhop 2>/dev/null; then
			if (( NO_RESTART == 1 )); then
				say "сервис активен — перезапуск отложен (--no-restart)"
			else
				systemctl restart bellhop || warn "не удалось перезапустить bellhop"
				say "сервис перезапущен на новом бинарнике"
			fi
		else
			say "сервис не запущен — старт вручную (шаги ниже)"
		fi
	fi
}

uninstall_tree() {
	printf '==> остановка сервиса\n'
	if have_systemd; then
		if [[ -f "$UNIT_DEST" ]]; then
			systemctl disable --now bellhop || warn "systemctl disable --now bellhop не удался"
			systemctl reset-failed bellhop 2>/dev/null || true
		else
			say "unit не установлен — останавливать нечего"
		fi
	else
		say "systemd не задействован — останавливать нечего"
	fi

	printf '==> удаление файлов\n'
	if [[ -e "$UNIT_DEST" ]]; then
		rm -f -- "$UNIT_DEST"
		say "удалён $UNIT_DEST"
	else
		say "$UNIT_DEST отсутствует"
	fi
	if have_systemd; then
		systemctl daemon-reload || warn "systemctl daemon-reload не удался"
	fi
	if [[ -e "$BIN_DEST" ]]; then
		rm -f -- "$BIN_DEST"
		say "удалён $BIN_DEST"
	else
		say "$BIN_DEST отсутствует"
	fi

	if (( PURGE == 1 )); then
		printf '==> --purge: удаление конфигурации и данных\n'
		remove_tree "$CONF_DIR"
		remove_tree "$DATA_DIR"
	else
		say "$CONF_DIR и $DATA_DIR сохранены (--purge удалит и их)"
	fi
}

next_steps() {
	printf '\nГотово. Дальше:\n'
	printf '  1. Проверьте %s: BELLHOP_PUBLIC_URL = https://<ваш-домен>\n' "$ENV_DEST"
	printf '     (без https панель не стартует; домен должен совпадать с сайтом в Caddyfile).\n'
	printf '  2. sudo systemctl enable --now bellhop\n'
	printf '  3. sudo systemctl status bellhop --no-pager\n'
	printf '  4. Пейринг — QR на экран, сканировать телефоном (токен одноразовый):\n'
	if [[ -n "$ROOT_PREFIX" ]]; then
		printf '       %s pair --env-file %s\n' "$BIN_DEST" "$ENV_DEST"
	else
		printf '       sudo %s pair\n' "$BIN_DEST"
	fi
	printf '  5. Caddy: возьмите deploy/Caddyfile, замените домен и положите в /etc/caddy/Caddyfile;\n'
	printf '     проверка и перезагрузка: sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy\n'
	printf '  6. Порт панели (8080) наружу не публикуйте: снаружи только 443 (плюс 80 для ACME).\n'
}

if [[ -n "$ROOT_PREFIX" ]]; then
	warn "ROOT_PREFIX=$ROOT_PREFIX: все пути установки подменены на тестовый префикс"
fi

if (( UNINSTALL == 1 )); then
	uninstall_tree
	printf '\nГотово: сервис и файлы сняты.'
	if (( PURGE == 1 )); then
		printf ' Конфигурация и данные удалены (--purge).\n'
	else
		printf ' Конфигурация и данные на месте.\n'
	fi
else
	install_tree
	next_steps
fi
