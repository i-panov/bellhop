package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// errUnexpectedCommand — неожиданная команда в подменном исполнителе.
var errUnexpectedCommand = errors.New("unexpected command")

// sensorNow — метка времени снимка датчиков.
var sensorNow = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

// fakeSensorSeries — подменная история серий: запоминает параметры запроса.
type fakeSensorSeries struct {
	names      []string
	points     []metrics.Point
	namesErr   error
	historyErr error

	gotSeries string
	gotRes    int
	gotFrom   int64
	gotTo     int64
	gotBucket int
}

// SeriesHistory запоминает параметры и отдаёт заготовленные точки.
func (fake *fakeSensorSeries) SeriesHistory(_ context.Context, series string, res int, from, to int64, bucket int) ([]metrics.Point, error) {
	fake.gotSeries, fake.gotRes, fake.gotFrom, fake.gotTo, fake.gotBucket = series, res, from, to, bucket
	if fake.historyErr != nil {
		return nil, fake.historyErr
	}

	return fake.points, nil
}

// SeriesNames отдаёт заготовленный список серий.
func (fake *fakeSensorSeries) SeriesNames(context.Context) ([]string, error) {
	return fake.names, fake.namesErr
}

// newSensorsServer собирает сервер с подменными датчиками и историей.
func newSensorsServer(t *testing.T, sensors *metrics.Sensors, series SensorSeries) *Server {
	t.Helper()

	return New(withScriptDeps(t, Deps{
		Version: "test-1",
		Broker:  NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: emptyHistory{},
		Auth:    stubAuth{},
		Sensors: sensors,
		Series:  series,
	}))
}

// writeSensorFixture создаёт файл внутри синтетического корня.
func writeSensorFixture(t *testing.T, root, relative, content string) {
	t.Helper()

	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

// sensorSnapshotCollector собирает коллектор, который уже отдал один снимок.
func sensorSnapshotCollector(t *testing.T) *metrics.Sensors {
	t.Helper()

	sysRoot := t.TempDir()
	procRoot := t.TempDir()
	mount := t.TempDir()
	sensors := metrics.NewSensors()
	sensors.SysRoot = sysRoot
	sensors.ProcRoot = procRoot
	sensors.Logger = slog.New(slog.DiscardHandler)
	sensors.PingTargets = []string{"1.1.1.1"}
	sensors.PingFn = func(context.Context, string, time.Duration) (time.Duration, error) {
		return 12*time.Millisecond + 500*time.Microsecond, nil
	}
	sensors.LookPath = func(name string) (string, error) {
		return "/usr/bin/" + name, nil
	}
	sensors.Runner = func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "vcgencmd":
			return []byte("throttled=0x0\n"), nil
		case name == "smartctl":
			return []byte("Temperature: 38 Celsius\n"), nil
		default:
			return nil, errUnexpectedCommand
		}
	}
	writeSensorFixture(t, sysRoot, "class/hwmon/hwmon0/name", "coretemp\n")
	writeSensorFixture(t, sysRoot, "class/hwmon/hwmon0/temp1_input", "48500\n")
	writeSensorFixture(t, sysRoot, "class/hwmon/hwmon0/temp1_label", "Package id 0\n")
	writeSensorFixture(t, sysRoot, "class/net/eth0/operstate", "up\n")
	writeSensorFixture(t, procRoot, "mounts", "/dev/sda1 "+mount+" ext4 rw 0 0\n")
	writeSensorFixture(t, procRoot, "net/dev", sensorNetDev+"  eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0\n")

	sensors.PingRound(t.Context())
	sensors.SmartRound(t.Context())
	sensors.PiRound(t.Context())
	sensors.Tick(sensorNow)
	writeSensorFixture(t, procRoot, "net/dev", sensorNetDev+"  eth0: 3000 1 0 0 0 0 0 0 4000 1 0 0 0 0 0 0\n")
	sensors.Tick(sensorNow.Add(time.Second))

	return sensors
}

// sensorGet выполняет GET маршрута датчиков.
func sensorGet(t *testing.T, srv *Server, path string, withSession bool) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if withSession {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return rec
}

func TestSensorsSnapshotShape(t *testing.T) {
	t.Parallel()

	srv := newSensorsServer(t, sensorSnapshotCollector(t), &fakeSensorSeries{})
	rec := sensorGet(t, srv, "/api/sensors", true)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var snapshot metrics.SensorSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.At.IsZero() {
		t.Error("at is zero")
	}
	if len(snapshot.Temperatures) != 1 || snapshot.Temperatures[0].Series != "temp.coretemp.Package id 0" {
		t.Errorf("temperatures = %+v", snapshot.Temperatures)
	}
	if len(snapshot.Network) != 1 || snapshot.Network[0].RxBps != 2000 || snapshot.Network[0].TxBps != 2000 {
		t.Errorf("network = %+v, want eth0 rx 2000 tx 2000", snapshot.Network)
	}
	if len(snapshot.Disks) != 1 || snapshot.Disks[0].TotalBytes == 0 {
		t.Errorf("disks = %+v", snapshot.Disks)
	}
	if len(snapshot.Pings) != 1 || !snapshot.Pings[0].OK || snapshot.Pings[0].RTTMs != 12.5 {
		t.Errorf("pings = %+v, want ok with 12.5ms", snapshot.Pings)
	}
	if len(snapshot.Smart) != 1 || snapshot.Smart[0].TempC != 38 {
		t.Errorf("smart = %+v", snapshot.Smart)
	}
	if snapshot.Pi == nil || snapshot.Pi.Throttled != 0 {
		t.Errorf("pi = %+v, want throttled 0", snapshot.Pi)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatalf("decode fields: %v", err)
	}
	for name, raw := range fields {
		if name == "at" || name == "pi" {
			continue
		}
		if strings.TrimSpace(string(raw)) == "null" {
			t.Errorf("field %q is null, want an array", name)
		}
	}
}

func TestSensorsNoDataBeforeFirstTick(t *testing.T) {
	t.Parallel()

	srv := newSensorsServer(t, metrics.NewSensors(), &fakeSensorSeries{})
	rec := sensorGet(t, srv, "/api/sensors", true)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "no_data" {
		t.Errorf("code = %q, want no_data", body.Code)
	}
}

func TestSensorRoutesUnavailableWithoutDependencies(t *testing.T) {
	t.Parallel()

	srv := newSensorsServer(t, nil, nil)
	for _, path := range []string{"/api/sensors", "/api/sensors/history?series=temp.a", "/api/sensors/series"} {
		rec := sensorGet(t, srv, path, true)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", path, rec.Code)
		}
		var body errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if body.Code != "sensors_unavailable" {
			t.Errorf("%s code = %q, want sensors_unavailable", path, body.Code)
		}
	}
}

func TestSensorsHistoryRanges(t *testing.T) {
	t.Parallel()

	cases := []struct {
		rangeName  string
		wantRes    int
		wantBucket int
	}{
		{rangeName: "1h", wantRes: 60, wantBucket: 60},
		{rangeName: "8h", wantRes: 60, wantBucket: 60},
		{rangeName: "24h", wantRes: 60, wantBucket: 300},
		{rangeName: "7d", wantRes: 600, wantBucket: 1800},
		{rangeName: "30d", wantRes: 600, wantBucket: 7200},
		{rangeName: "", wantRes: 60, wantBucket: 300},
	}
	for _, testCase := range cases {
		t.Run(testCase.rangeName, func(t *testing.T) {
			t.Parallel()

			points := []metrics.Point{{
				At:    time.Unix(sensorNow.Unix(), 0).UTC(),
				Value: 42.5,
			}}
			history := &fakeSensorSeries{names: []string{"temp.cpu.package"}, points: points}
			srv := newSensorsServer(t, metrics.NewSensors(), history)

			path := "/api/sensors/history?series=temp.cpu.package&range=" + testCase.rangeName
			rec := sensorGet(t, srv, path, true)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
			}
			if history.gotRes != testCase.wantRes || history.gotBucket != testCase.wantBucket {
				t.Errorf("res/bucket = %d/%d, want %d/%d",
					history.gotRes, history.gotBucket, testCase.wantRes, testCase.wantBucket)
			}
			if history.gotSeries != "temp.cpu.package" {
				t.Errorf("series = %q", history.gotSeries)
			}
			now := time.Now().Unix()
			if history.gotFrom >= history.gotTo || history.gotTo < now-60 || history.gotTo > now+5 {
				t.Errorf("range = [%d, %d), want a non-empty window ending now", history.gotFrom, history.gotTo)
			}
			var response []map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(response) != 1 {
				t.Fatalf("response = %+v, want one point", response)
			}
			if _, ok := response[0]["value"]; !ok {
				t.Errorf("point %+v has no value field", response[0])
			}
			if _, ok := response[0]["at"]; !ok {
				t.Errorf("point %+v has no at field", response[0])
			}
			if _, ok := response[0]["cpu"]; ok {
				t.Errorf("point %+v leaks host metric fields", response[0])
			}
		})
	}
}

func TestSensorsHistoryUnknownSeries(t *testing.T) {
	t.Parallel()

	history := &fakeSensorSeries{names: []string{"temp.cpu.package"}}
	srv := newSensorsServer(t, metrics.NewSensors(), history)
	rec := sensorGet(t, srv, "/api/sensors/history?series=temp.evil&range=1h", true)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "unknown_series" {
		t.Errorf("code = %q, want unknown_series", body.Code)
	}
	if history.gotSeries != "" {
		t.Error("unknown series reached the store")
	}
}

func TestSensorsHistoryRejectsBadRange(t *testing.T) {
	t.Parallel()

	srv := newSensorsServer(t, metrics.NewSensors(), &fakeSensorSeries{names: []string{"temp.a"}})
	rec := sensorGet(t, srv, "/api/sensors/history?series=temp.a&range=42y", true)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "bad_range" {
		t.Errorf("code = %q, want bad_range", body.Code)
	}
}

func TestSensorSeriesList(t *testing.T) {
	t.Parallel()

	history := &fakeSensorSeries{names: []string{"temp.a", "net.eth0.rx_bps"}}
	srv := newSensorsServer(t, metrics.NewSensors(), history)
	rec := sensorGet(t, srv, "/api/sensors/series", true)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"series":["temp.a","net.eth0.rx_bps"]}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}

	empty := newSensorsServer(t, metrics.NewSensors(), &fakeSensorSeries{})
	rec = sensorGet(t, empty, "/api/sensors/series", true)
	if got, want := strings.TrimSpace(rec.Body.String()), `{"series":[]}`; got != want {
		t.Errorf("empty body = %s, want %s", got, want)
	}
}

func TestSensorRoutesRequireSession(t *testing.T) {
	t.Parallel()

	srv := newSensorsServer(t, metrics.NewSensors(), &fakeSensorSeries{})
	paths := []string{
		"/api/sensors",
		"/api/sensors/history?series=temp.a&range=1h",
		"/api/sensors/series",
	}
	handler := srv.Handler()
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			var body errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.Code != "unauthorized" {
				t.Errorf("code = %q, want unauthorized", body.Code)
			}
		})
	}
}

// sensorNetDev — шапка /proc/net/dev для фикстуры.
const sensorNetDev = "Inter-|   Receive                                                |  Transmit\n" +
	" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"

func TestSensorSeriesListHidesEphemeral(t *testing.T) {
	t.Parallel()

	history := &fakeSensorSeries{names: []string{
		"temp.coretemp.Package id 0",
		"net.eth0.rx_bps",
		"net.lo.rx_bps",
		"net.veth1234.rx_bps",
		"disk./.used_bytes",
		"disk./tmp/containerd-mount123.used_bytes",
		"disk./var/lib/docker/tmp/buildkit-mount42.total_bytes",
	}}
	srv := newSensorsServer(t, metrics.NewSensors(), history)
	rec := sensorGet(t, srv, "/api/sensors/series", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	body := decodeScriptBody[seriesBody](t, rec)
	want := []string{"temp.coretemp.Package id 0", "net.eth0.rx_bps", "disk./.used_bytes"}
	if !slices.Equal(body.Series, want) {
		t.Errorf("series = %v, want %v", body.Series, want)
	}
}
