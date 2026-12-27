package big

import (
	. "github.com/onsi/ginkgo/v2"
)

// Five specs: two calls of It, one of Specify, and two of Entry. Describe and DescribeTable are not specs.
var _ = Describe("big", func() {
	It("one", func() {})
	ginkgo.It("two", func() {})
	Specify("three", func() {})
	DescribeTable("table", func(int) {},
		Entry("four", 4),
		Entry("five", 5),
	)
})
