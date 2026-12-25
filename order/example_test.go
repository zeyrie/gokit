package order_test

import (
	"fmt"

	"github.com/zeyrie/gokit/order"
)

func Example() {
	first, _ := order.Between("", "")
	last, _ := order.Between(first, "")
	middle, _ := order.Between(first, last)
	fmt.Println(first < middle, middle < last)
	// Output: true true
}
