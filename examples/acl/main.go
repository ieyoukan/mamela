package main

import (
	"github.com/ieyoukan/mamela/examples/accessprovider"
	"github.com/ieyoukan/mamela/provider/sdk"
)

func main() { sdk.Serve(accessprovider.ACL()) }
