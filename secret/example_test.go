package secret_test

import (
	"bytes"
	"crypto/rand"
	"fmt"

	"github.com/zeyrie/crowzex/pkg/secret"
)

func Example() {
	secrets := secret.NewGenerator(rand.Reader)

	value, err := secrets.New()
	if err != nil {
		fmt.Println(err)
		return
	}
	token := "myapp_" + value // shown to the client once
	stored := secret.Hash(token)

	fmt.Println(bytes.Equal(stored, secret.Hash(token)))
	fmt.Println(bytes.Equal(stored, secret.Hash("myapp_guess")))
	// Output:
	// true
	// false
}
