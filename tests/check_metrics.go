package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func checkMetrics(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open metrics: %w", err)
	}
	defer file.Close()

	type point struct {
		Attributes map[string]string
		Value      float64
	}
	type metric struct {
		Name string
		Data struct {
			DataPoints []point
		}
	}
	type document struct {
		Resource     map[string]string
		ScopeMetrics []struct{ Metrics []metric }
	}
	decoder := json.NewDecoder(file)
	found := map[string]bool{}
	for {
		var data document
		if err := decoder.Decode(&data); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("decode metrics: %w", err)
		}
		if data.Resource["service.name"] != "worker-a" {
			return fmt.Errorf("unexpected metric resource: %v", data.Resource)
		}
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				var parent, child float64
				switch m.Name {
				case "sample.dice":
					parent, child = 3, 4
				case "Requests":
					parent, child = 1, 2
				default:
					continue
				}
				parentFound, childFound := false, false
				for _, p := range m.Data.DataPoints {
					if p.Attributes["alpha"] != "shared" || p.Attributes["zeta"] != "parent" {
						continue
					}
					if p.Value == parent && p.Attributes["child.value"] == "" {
						parentFound = true
					}
					if p.Value == child && p.Attributes["child.value"] == "before-start" {
						childFound = true
					}
				}
				if parentFound && childFound {
					found[m.Name] = true
				}
			}
		}
	}
	if !found["sample.dice"] || !found["Requests"] {
		return fmt.Errorf("missing expected metric datapoints: %v", found)
	}
	fmt.Println("Validated metrics")
	return nil
}
