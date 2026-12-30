package mak

import (
	"slices"
	"testing"
)

func Test_parseSFL(t *testing.T) {
	type args struct {
		s []string
	}
	tests := []struct {
		name   string
		args   args
		wantSs []string
	}{
		{
			name:   "empty",
			args:   args{s: []string{}},
			wantSs: []string{},
		},
		{
			name:   "simple",
			args:   args{s: []string{`"a", "b", "c"`}},
			wantSs: []string{"a", "b", "c"},
		},
		{
			name:   "split input",
			args:   args{s: []string{`"a", "b"`, `"c"`}},
			wantSs: []string{"a", "b", "c"},
		},
		{
			name:   "with comma string",
			args:   args{s: []string{`"a, b", "c", "d"`}},
			wantSs: []string{"a, b", "c", "d"},
		},
		{
			name:   "single item",
			args:   args{s: []string{`"only-group"`}},
			wantSs: []string{"only-group"},
		},
		{
			name:   "ignores structured field parameters",
			args:   args{s: []string{`"promo";reason="expired", "other";flag`}},
			wantSs: []string{"promo", "other"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if gotSs := parseSFL(tt.args.s); !slices.Equal(gotSs, tt.wantSs) {
				t.Errorf("parseSFL() = %v, want %v", gotSs, tt.wantSs)
			}
		})
	}
}
