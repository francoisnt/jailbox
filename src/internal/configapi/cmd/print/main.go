// Print the declarations from this tree without any runtime dependencies.
package main

import (
	"encoding/json"
	"log"
	"os"

	"github.com/francoisnt/jailbox/internal/configapi"
)

var revision string

func main() {
	s := configapi.Public
	s.Revision = revision
	if err := json.NewEncoder(os.Stdout).Encode(s); err != nil {
		log.Fatal(err)
	}
}
