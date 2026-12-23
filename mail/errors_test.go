package mail_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/zeyrie/crowzex/pkg/mail"
)

func TestIsPermanent(t *testing.T) {
	cause := errors.New("no such user")
	permanent := &mail.PermanentError{Err: cause}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"other error", cause, false},
		{"permanent", permanent, true},
		{"wrapped permanent", fmt.Errorf("send welcome mail: %w", permanent), true},
	}
	for _, tt := range tests {
		if got := mail.IsPermanent(tt.err); got != tt.want {
			t.Errorf("%s: IsPermanent = %v, want %v", tt.name, got, tt.want)
		}
	}
	if !errors.Is(permanent, cause) {
		t.Error("PermanentError hides its cause")
	}
}
