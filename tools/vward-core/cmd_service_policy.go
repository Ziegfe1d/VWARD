package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

// servicePolicyPlan runs the same policy decision for saved or synthetic inputs.
// It does not open an RCI connection or create an ownership record.
func servicePolicyPlan(catalogPath string, input io.Reader, output io.Writer) error {
	return servicePolicyPlanFrom(catalogPath, input, output, nil, nil)
}

// The fresh path accepts policy hypotheses on stdin and gets configuration
// and ownership from the router and the local journal.
func servicePolicyPlanFrom(catalogPath string, input io.Reader, output io.Writer, read func() (*ndm.Model, error), j *journal.Journal) error {
	index, err := readServiceCatalog(catalogPath)
	if err != nil {
		return err
	}
	var request struct {
		adaptive.ServicePolicyInput
		NativeConfig string                      `json:"native_config"`
		Tunnel       string                      `json:"tunnel"`
		Owned        *adaptive.ServiceRouteImage `json:"owned"`
		OwnedPolicy  adaptive.ServicePolicy      `json:"owned_policy"`
		Observation  *adaptive.Result            `json:"observation"`
	}
	if err := decodeServicePlan(input, &request); err != nil {
		return fmt.Errorf("service policy input: %w", err)
	}
	if read != nil && (request.NativeConfig != "" || request.Owned != nil || request.OwnedPolicy != "") {
		return errors.New("fresh service plan takes configuration and ownership from the router")
	}
	var decision adaptive.ServicePolicyDecision
	if request.Observation != nil {
		decision, err = index.DecideObserved(request.ServicePolicyInput, *request.Observation)
	} else {
		decision, err = index.Decide(request.ServicePolicyInput)
	}
	if err != nil {
		return err
	}
	if request.NativeConfig != "" || read != nil {
		var model *ndm.Model
		if read == nil {
			model = ndm.ParseRunning(request.NativeConfig)
		} else {
			model, err = read()
			if err != nil {
				return err
			}
			record, err := adaptive.RecoverServiceRouteOwnership(j, model, request.Service)
			if err != nil {
				return err
			}
			if record != nil {
				request.Owned, request.OwnedPolicy = &record.Image, record.Policy
			}
		}
		var transaction *plan.Plan
		if decision.Policy == adaptive.ServicePerDomain && request.Owned != nil {
			transaction, err = adaptive.BuildServiceModeWithdrawal(model, request.Service,
				adaptive.OwnedServiceRoute{Policy: request.OwnedPolicy, Image: *request.Owned})
		} else {
			transaction, err = adaptive.BuildServiceRoute(model, request.Service, request.Tunnel, decision, request.Owned)
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(struct {
			adaptive.ServicePolicyDecision
			Steps []plan.Step `json:"steps"`
		}{decision, transaction.Steps})
	}
	return json.NewEncoder(output).Encode(decision)
}

func readServiceCatalog(catalogPath string) (*adaptive.ServiceCatalog, error) {
	services, err := readServiceCatalogEntries(catalogPath)
	if err != nil {
		return nil, err
	}
	return adaptive.NewServiceCatalog(services)
}

func readServiceCatalogEntries(catalogPath string) ([]adaptive.CatalogService, error) {
	catalogFile, err := os.Open(catalogPath)
	if err != nil {
		return nil, err
	}
	defer catalogFile.Close()
	var catalog struct {
		Services []adaptive.CatalogService `json:"services"`
	}
	if err := decodeServicePlan(catalogFile, &catalog); err != nil {
		return nil, fmt.Errorf("service catalog: %w", err)
	}
	return catalog.Services, nil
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
