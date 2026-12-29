package size

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"512", 512, false},
		{"512B", 512, false},
		{"1K", 1 << 10, false},
		{"2KB", 2 << 10, false},
		{"3KiB", 3 << 10, false},
		{"512M", 512 << 20, false},
		{"2G", 2 << 30, false},
		{"1.5G", 3 << 29, false},
		{"10GB", 10 << 30, false},
		{"1T", 1 << 40, false},
		{"2g", 2 << 30, false},
		{" 4G ", 4 << 30, false},
		{"", 0, true},
		{"abc", 0, true},
		{"10X", 0, true},
		{"-5G", 0, true},
		{"G", 0, true},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("Parse(%q): expected error, got %d", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q): unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestFormat(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{512, "512B"},
		{2 << 10, "2K"},
		{512 << 20, "512M"},
		{2 << 30, "2G"},
		{3 << 30, "3G"},
		{1<<30 + 512<<20, "1536M"}, // 1.5G is evenly divisible by MiB
		{1<<30 + 1, "1073741825B"}, // odd value falls back to bytes
	}
	for _, c := range cases {
		if got := Format(c.in); got != c.want {
			t.Errorf("Format(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}
