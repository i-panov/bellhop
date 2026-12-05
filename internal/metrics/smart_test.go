package metrics

import "testing"

func TestParseSMARTTemp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		line string
		want float64
		ok   bool
	}{
		{
			name: "sata plain",
			line: "194 Temperature_Celsius 0x0022 100 100 000 Old_age Always - 38",
			want: 38,
			ok:   true,
		},
		{
			name: "sata parenthesized",
			line: "194 Temperature_Celsius 0x0022 036 045 000 Old_age Always - 36 (0 20 0 0 0)",
			want: 36,
			ok:   true,
		},
		{
			name: "airflow attribute",
			line: "190 Airflow_Temperature_Cel 0x0022 069 050 045 Old_age Always - 31 (Min/Max 25/45)",
			want: 31,
			ok:   true,
		},
		{
			name: "nvme",
			line: "Temperature:                        41 Celsius",
			want: 41,
			ok:   true,
		},
		{
			name: "nvme sensor",
			line: "Temperature Sensor 1:               42 Celsius",
			want: 42,
			ok:   true,
		},
		{
			name: "not a temperature attribute",
			line: "194 Power_On_Hours 0x0032 099 099 000 Old_age Always - 1234",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := parseSMARTTemp([]byte(tt.line + "\n"))
			if got != tt.want || ok != tt.ok {
				t.Errorf("parseSMARTTemp(%q) = %v, %v; want %v, %v", tt.line, got, ok, tt.want, tt.ok)
			}
		})
	}
}
