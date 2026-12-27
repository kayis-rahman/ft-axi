// Command xcrun stands in for Apple's in tests: it answers any call with the
// simulator list in the file DEVICES names.
package main

import "os"

func main() {
	b, err := os.ReadFile(os.Getenv("DEVICES"))
	if err != nil {
		panic(err)
	}
	os.Stdout.Write(b)
}
