// safeInternalPath пускает только внутренние абсолютные пути: протокол-
// относительные (`//evil`), замаскированные (`/\evil`) и хеш отбрасываются,
// чтобы redirect не превратился в открытый редирект.
export function safeInternalPath(value: string | undefined): string {
	if (
		value === undefined ||
		!value.startsWith("/") ||
		value.startsWith("//") ||
		value.includes("\\")
	) {
		return "/";
	}
	const [path] = value.split("#");
	return path === "" ? "/" : path;
}
