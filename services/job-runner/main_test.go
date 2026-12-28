package main

import "testing"

func TestPoolSize(t *testing.T) {
	tests := []struct {
		name        string
		defaultSize int32
		workers     map[string]int
		want        int32
	}{
		{"the default is enough", 12, map[string]int{"core": 2, "testmod": 2}, 12},
		{"one per worker, and four", 4, map[string]int{"core": 2, "testmod": 5}, 11},
		{"no workers", 4, nil, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := poolSize(tt.defaultSize, tt.workers); got != tt.want {
				t.Errorf("poolSize = %d, want %d", got, tt.want)
			}
		})
	}
}
