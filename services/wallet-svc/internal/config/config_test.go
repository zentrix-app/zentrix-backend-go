package config

import (
	"testing"
)

func TestConfig_IsProduction(t *testing.T) {
	tests := []struct {
		env  string
		want bool
	}{
		{"production", true},
		{"PRODUCTION", true},
		{"prod", true},
		{"PROD", true},
		{"development", false},
		{"staging", false},
		{"local", false},
		{"", false},
	}

	for _, tt := range tests {
		cfg := &Config{Environment: tt.env}
		if got := cfg.IsProduction(); got != tt.want {
			t.Errorf("IsProduction() for env %q = %v, want %v", tt.env, got, tt.want)
		}
	}
}

func TestConfig_IsSwaggerEnabled(t *testing.T) {
	bTrue := true
	bFalse := false

	tests := []struct {
		name          string
		env           string
		enableSwagger *bool
		want          bool
	}{
		{
			name:          "development default",
			env:           "development",
			enableSwagger: nil,
			want:          true,
		},
		{
			name:          "production default (disabled)",
			env:           "production",
			enableSwagger: nil,
			want:          false,
		},
		{
			name:          "production with explicit enable override",
			env:           "production",
			enableSwagger: &bTrue,
			want:          true,
		},
		{
			name:          "development with explicit disable override",
			env:           "development",
			enableSwagger: &bFalse,
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				Environment: tt.env,
				Server: ServerConfig{
					EnableSwagger: tt.enableSwagger,
				},
			}
			if got := cfg.IsSwaggerEnabled(); got != tt.want {
				t.Errorf("IsSwaggerEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestConfig_SwaggerURL(t *testing.T) {
	tests := []struct {
		name        string
		baseURL     string
		port        string
		swaggerPath string
		want        string
	}{
		{
			name:        "default fallback to localhost",
			baseURL:     "",
			port:        "8081",
			swaggerPath: "/swagger",
			want:        "http://localhost:8081/swagger/",
		},
		{
			name:        "custom baseURL without trailing slash",
			baseURL:     "https://api.zentrix.io",
			port:        "8081",
			swaggerPath: "/swagger",
			want:        "https://api.zentrix.io/swagger/",
		},
		{
			name:        "custom baseURL with trailing slash",
			baseURL:     "https://api.zentrix.io/",
			port:        "8081",
			swaggerPath: "/swagger",
			want:        "https://api.zentrix.io/swagger/",
		},
		{
			name:        "custom swagger path without leading slash",
			baseURL:     "https://api.zentrix.io",
			port:        "8081",
			swaggerPath: "docs",
			want:        "https://api.zentrix.io/docs/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				Server: ServerConfig{
					BaseURL:     tt.baseURL,
					Port:        tt.port,
					SwaggerPath: tt.swaggerPath,
				},
			}
			if got := cfg.SwaggerURL(); got != tt.want {
				t.Errorf("SwaggerURL() = %q, want %q", got, tt.want)
			}
		})
	}
}
