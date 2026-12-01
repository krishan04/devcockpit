package main

import "testing"

func TestValidateMarkdownPlan(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		content string
		wantErr bool
	}{
		{
			name:    "valid markdown plan",
			path:    "/workspace/implementation_plan.md",
			content: "# Plan\n\n- [ ] Step 1\n",
			wantErr: false,
		},
		{
			name:    "non-md extension",
			path:    "/workspace/plan.txt",
			content: "# Plan\n",
			wantErr: true,
		},
		{
			name:    "empty content",
			path:    "/workspace/plan.md",
			content: "   \n\t  ",
			wantErr: true,
		},
		{
			name:    "null byte content",
			path:    "/workspace/plan.md",
			content: "# Plan\x00binary",
			wantErr: true,
		},
		{
			name:    "invalid utf8",
			path:    "/workspace/plan.md",
			content: string([]byte{0xff, 0xfe, 0xfd}),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMarkdownPlan(tc.path, tc.content)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateMarkdownPlan(%q) err=%v, wantErr=%v", tc.path, err, tc.wantErr)
			}
		})
	}
}
