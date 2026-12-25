package order_test

import (
	"fmt"

	"github.com/zeyrie/gokit/order"
)

func Example() {
	first, _ := order.Between("", "")
	last, _ := order.Between(first, "")
	middle, _ := order.Between(first, last)
	before, _ := order.Between("", first)
	fmt.Println(before, first, middle, last)
	// Output: Zz a0 a0V a1
}
