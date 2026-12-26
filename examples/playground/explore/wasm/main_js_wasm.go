// Command wasm exposes one serial experiment to a dedicated browser worker.
package main

import (
	"encoding/json"
	"syscall/js"

	"RPCinGo/examples/playground/explore"
)

func main() {
	var run *explore.Experiment
	js.Global().Set("rpcExplore", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var cmd struct {
			Reset   *explore.Config `json:"reset"`
			Key     string          `json:"key"`
			Failure int             `json:"failure"`
		}
		if len(args) != 1 || json.Unmarshal([]byte(args[0].String()), &cmd) != nil {
			return nil
		}
		var response any
		if cmd.Reset != nil {
			next, err := explore.New(*cmd.Reset)
			if err != nil {
				return nil
			}
			run = next
			response = run.Names()
		} else {
			if run == nil {
				return nil
			}
			result, err := run.Step(cmd.Key, cmd.Failure)
			if err != nil {
				return nil
			}
			response = result
		}
		data, err := json.Marshal(response)
		if err != nil {
			return nil
		}
		return string(data)
	}))
	select {}
}
