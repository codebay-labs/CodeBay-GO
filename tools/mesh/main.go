// Command mesh prepares private node configurations and combines local pairing invitations.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/codebay-labs/codebay-go/internal/mesh"
)

func main() {
	if len(os.Args) < 4 {
		log.Fatal("mesh init <address:port> <address:port> ... | mesh add <mesh.json> <address:port> | mesh invite <pair.json> <pair.json> ...")
	}
	switch os.Args[1] {
	case "init", "add":
		var configs []mesh.Config
		var err error
		if os.Args[1] == "init" {
			configs, err = mesh.Provision(os.Args[2:])
		} else {
			existing, e := mesh.Load(os.Args[2])
			if e != nil || existing == nil {
				log.Fatal("cannot load existing mesh identity")
			}
			configs, err = existing.Extend(os.Args[3:])
		}
		if err != nil {
			log.Fatal(err)
		}
		if err = os.Mkdir("mesh-config", 0700); err != nil {
			log.Fatal(err)
		}
		roster, err := json.MarshalIndent(configs[0].Peers, "", "  ")
		if err != nil {
			log.Fatal(err)
		}
		if err = os.WriteFile("mesh-config/peers.json", roster, 0600); err != nil {
			log.Fatal(err)
		}
		for _, cfg := range configs {
			data, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				log.Fatal(err)
			}
			if err = os.WriteFile(fmt.Sprintf("mesh-config/node-%d.json", cfg.Node), data, 0600); err != nil {
				log.Fatal(err)
			}
		}
	case "invite":
		var invites []string
		for _, path := range os.Args[2:] {
			data, err := os.ReadFile(path)
			if err != nil {
				log.Fatal(err)
			}
			var response struct {
				Result struct {
					Payload string `json:"payload"`
				} `json:"result"`
			}
			if json.Unmarshal(data, &response) != nil || !json.Valid([]byte(response.Result.Payload)) {
				log.Fatal("invalid chat.pair.start response")
			}
			invites = append(invites, response.Result.Payload)
		}
		data, err := json.Marshal(invites)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("codebay://mesh#" + string(data))
	default:
		log.Fatal("unknown command")
	}
}
