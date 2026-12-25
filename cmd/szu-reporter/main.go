package main

import (
	"github.com/ljj13/SZU-electricity-reporter/internal/reporter"
	"os"
)

func main() { os.Exit(reporter.Main(os.Args[1:])) }
