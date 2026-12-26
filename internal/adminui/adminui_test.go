package adminui

import (
	"testing"
	"testing/fstest"
)

func TestHasIndexHTML(t *testing.T) {
	tests := []struct {
		name string
		fs   fstest.MapFS
		want bool
	}{
		{
			name: "present",
			fs: fstest.MapFS{
				"index.html": &fstest.MapFile{Data: []byte("<!doctype html>")},
			},
			want: true,
		},
		{
			name: "placeholder only",
			fs: fstest.MapFS{
				".gitkeep": &fstest.MapFile{},
			},
			want: false,
		},
		{
			name: "index is directory",
			fs: fstest.MapFS{
				"index.html/asset.js": &fstest.MapFile{Data: []byte("asset")},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasIndexHTML(tt.fs); got != tt.want {
				t.Errorf("hasIndexHTML() = %v, want %v", got, tt.want)
			}
		})
	}
}
