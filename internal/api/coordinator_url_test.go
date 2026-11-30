package api

import "testing"

func TestCoordinatorEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		address  string
		endpoint string
		want     string
		wantErr  bool
	}{
		{
			name:     "address without scheme",
			address:  "yahba-coordinator:9090",
			endpoint: "/api/v1/agents",
			want:     "http://yahba-coordinator:9090/api/v1/agents",
		},
		{
			name:     "address with scheme",
			address:  "http://yahba-coordinator:9090",
			endpoint: "/api/v1/agents",
			want:     "http://yahba-coordinator:9090/api/v1/agents",
		},
		{
			name:     "address with base path",
			address:  "http://yahba-coordinator:9090/proxy",
			endpoint: "/api/v1/agents",
			want:     "http://yahba-coordinator:9090/proxy/api/v1/agents",
		},
		{
			name:     "endpoint query",
			address:  "yahba-coordinator:9090",
			endpoint: "/api/v1/tests/id?summary=true",
			want:     "http://yahba-coordinator:9090/api/v1/tests/id?summary=true",
		},
		{
			name:     "unsupported scheme",
			address:  "ftp://yahba-coordinator:9090",
			endpoint: "/api/v1/agents",
			wantErr:  true,
		},
		{
			name:     "missing host",
			address:  "http:///coordinator",
			endpoint: "/api/v1/agents",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CoordinatorEndpoint(tt.address, tt.endpoint)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CoordinatorEndpoint() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("CoordinatorEndpoint() = %q, want %q", got, tt.want)
			}
		})
	}
}
