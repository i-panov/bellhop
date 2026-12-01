// JS-бюджет поднят со 150 до 170 kB: дашборд подключает uPlot и графики
// метрик, а экраны скриптов/Docker тянут Radix Dialog и SSE-обвязку.
// CSS-бюджет не менялся: стили общие, Tailwind собирает один небольшой файл.
export default [
	{
		path: "../internal/webui/dist/assets/*.js",
		limit: "170 kB",
	},
	{
		path: "../internal/webui/dist/assets/*.css",
		limit: "30 kB",
	},
];
