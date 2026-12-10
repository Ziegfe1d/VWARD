package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
)

// servicePolicyPlan runs the same policy decision for saved or synthetic inputs.
// It does not open an RCI connection or create an ownership record.
func servicePolicyPlan(catalogPath string, input io.Reader, output io.Writer) error {
	catalogFile, err := os.Open(catalogPath)
	if err != nil {
		return err
	}
	defer catalogFile.Close()
	var catalog struct {
		Services []adaptive.CatalogService `json:"services"`
	}
	if err := decodeServicePlan(catalogFile, &catalog); err != nil {
		return fmt.Errorf("service catalog: %w", err)
	}
	index, err := adaptive.NewServiceCatalog(catalog.Services)
	if err != nil {
		return err
	}
	var request adaptive.ServicePolicyInput
	if err := decodeServicePlan(input, &request); err != nil {
		return fmt.Errorf("service policy input: %w", err)
	}
	decision, err := index.Decide(request)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(decision)
}

func decodeServicePlan(r io.Reader, value any) error {
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("JSON input exceeds 2 MiB")
	}
	return json.Unmarshal(data, value)
}
