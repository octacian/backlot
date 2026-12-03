package client

import (
	"encoding/hex"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func responseError() error {
	return &v1.PlanError{Code: "invalid_response", Message: "daemon response contains invalid identity, status, lifetime or lease fields"}
}
func validID(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
func validateInstance(response v1.InstanceResponse) error {
	instance := response.Instance
	if b := instance.Task; b != nil {
		if !validID(b.InstanceID) || !validID(b.Attempt) || !validID(b.Generation) || b.InstanceID == instance.ID || b.Name == "" || instance.Plan.Lifetime != v1.Disposable {
			return responseError()
		}
	}
	if instance.CheckoutParent != "" && !validID(instance.CheckoutParent) {
		return responseError()
	}
	if instance.Association != nil {
		if err := instance.Association.Validate(); err != nil {
			return err
		}
		parent := instance.CheckoutParent
		if parent == "" {
			parent = instance.Checkout.ID
		}
		if instance.Association.CheckoutParent != parent {
			return responseError()
		}
	}
	if response.StartupDetails != nil || response.Error != nil {
		return responseError()
	}
	if !validID(instance.ID) || !validID(instance.Checkout.ID) || !validID(instance.Operation.ID) || !filepath.IsAbs(instance.Checkout.Path) || instance.Plan.APIVersion != v1.Version || instance.Plan.Project == "" || instance.Plan.Scene == "" {
		return responseError()
	}
	if _, err := time.Parse(time.RFC3339Nano, instance.CreatedAt); err != nil {
		return responseError()
	}
	switch instance.Status {
	case v1.Preparing, v1.Prepared, v1.Cancelled, v1.Interrupted, v1.Starting, v1.RuntimeReady, v1.Stopping, v1.Stopped, v1.Destroyed, v1.Succeeded, v1.Failed:
	default:
		return responseError()
	}
	if instance.Operation.Status != instance.Status || len(instance.Operation.Allocations) != 1 {
		return responseError()
	}
	allocation := instance.Operation.Allocations[0]
	if !validID(allocation.ID) || allocation.OwnershipToken != "" || allocation.Kind != "private_snapshot" || (allocation.Phase != "intent" && allocation.Phase != "effect") {
		return responseError()
	}
	if instance.Status == v1.Prepared && allocation.Phase != "effect" {
		return responseError()
	}
	if response.LeaseToken != "" && !validID(response.LeaseToken) {
		return responseError()
	}
	switch instance.Plan.Lifetime {
	case v1.Persistent:
		if response.LeaseToken != "" || instance.LeaseExpiresAt != "" {
			return responseError()
		}
	case v1.Disposable:
		active := instance.Status == v1.Prepared || instance.Status == v1.Preparing || instance.Status == v1.Starting || instance.Status == v1.RuntimeReady || instance.Status == v1.Stopping
		if active {
			if _, err := time.Parse(time.RFC3339Nano, instance.LeaseExpiresAt); err != nil {
				return responseError()
			}
		} else if instance.LeaseExpiresAt != "" || response.LeaseToken != "" {
			return responseError()
		}
	default:
		return responseError()
	}
	return validateExecution(instance)
}

func validateExecution(instance v1.Instance) error {
	result := instance.Execution
	switch instance.Status {
	case v1.Starting, v1.RuntimeReady, v1.Stopping, v1.Stopped, v1.Succeeded, v1.Failed:
		if result == nil {
			return responseError()
		}
	}
	if result == nil {
		return nil
	}
	if s := result.Settlement; s != nil {
		if s.Validate() != nil || s.InstanceID != instance.ID || s.Attempt != result.Attempt {
			return responseError()
		}
	}
	if err := v1.ValidateBuildImages(instance.ID, result.BuildImages, result.ImageChangeWarnings); err != nil {
		return responseError()
	}
	if err := validateOutcome(instance.Status, result.TerminalExitCode, result.Cancelled, result.Failure, result.CollectionFailure, result.CleanupFailure, result.Components); err != nil {
		return err
	}
	for _, timestamp := range []string{result.CompletedAt, result.EvidenceObservedAt} {
		if timestamp != "" {
			if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil {
				return responseError()
			}
		}
	}
	if err := validateNativeCleanup(result.NativeCleanup, result.Attempt, result.Components, result.CleanupFailure, instance.NativeOwnershipWarnings, result.Settlement); err != nil {
		return err
	}
	if !validID(result.Attempt) {
		return responseError()
	}
	originID := instance.ID
	if instance.Task != nil {
		originID = instance.Task.InstanceID
	}
	if err := validateOrigin(originID, result.Origin); err != nil {
		return err
	}
	if instance.Status == v1.RuntimeReady && instance.Plan.Publish != nil && result.Origin == "" {
		return responseError()
	}
	if result.FailureDetail != nil && (result.FailureDetail.Code == "" || result.FailureDetail.Message == "" || result.Failure == "") {
		return responseError()
	}
	for _, detail := range result.CleanupDetails {
		if detail.Code == "" || detail.Message == "" || result.CleanupFailure == "" {
			return responseError()
		}
	}
	seenFixtures := map[string]bool{}
	for _, fixture := range result.Fixtures {
		key := fixture.Component + "/" + fixture.Name
		if fixture.Component == "" || fixture.Name == "" || seenFixtures[key] || fixture.Sensitive && fixture.Value != "" {
			return responseError()
		}
		seenFixtures[key] = true
	}
	for _, port := range result.Ports {
		if port < 1 || port > 65535 {
			return responseError()
		}
	}

	return nil
}

func validateOrigin(id, originText string) error {
	if originText != "" {
		origin, err := url.Parse(originText)
		if err != nil || origin.Scheme != "https" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || !strings.HasPrefix(origin.Hostname(), "bl-"+id[:40]+".") || origin.Port() == "" && strings.Contains(origin.Host, ":") {
			return responseError()
		}
		if origin.Port() != "" {
			port, err := strconv.Atoi(origin.Port())
			if err != nil || port < 1 || port > 65535 {
				return responseError()
			}
		}
	}
	return nil
}

// validateOutcome keeps portable results and runtime responses on the same named
// component/exit contract. Failed and cancelled outcomes retain original exits.
func validateOutcome(status v1.InstanceStatus, exit *int, cancelled bool, failure, collection, cleanup string, components []v1.ComponentResult) error {
	if exit != nil && (*exit < -1 || *exit > 255) {
		return responseError()
	}
	seen := map[string]bool{}
	for _, component := range components {
		if component.Name == "" || seen[component.Name] {
			return responseError()
		}
		seen[component.Name] = true
		switch component.Status {
		case "starting", "running", "ready", "completed", "stopped", "unknown", "skipped", "available":
		default:
			return responseError()
		}
		if component.ExitCode != nil && (*component.ExitCode < -1 || *component.ExitCode > 255) {
			return responseError()
		}
	}
	if status == v1.Succeeded {
		if cancelled || failure != "" || collection != "" || cleanup != "" || exit != nil && *exit != 0 {
			return responseError()
		}
	}
	return nil
}

func validateExportResult(result v1.ExportResult) error {
	if s := result.Settlement; s != nil && (s.Validate() != nil || s.InstanceID != result.InstanceID || s.Attempt != result.Attempt) {
		return responseError()
	}
	if err := v1.ValidateBuildImages(result.InstanceID, result.BuildImages, result.ImageChangeWarnings); err != nil {
		return responseError()
	}
	switch result.Status {
	case v1.Cancelled, v1.Interrupted, v1.Stopped, v1.Destroyed, v1.Succeeded, v1.Failed:
	default:
		return responseError()
	}
	if err := validateNativeCleanup(result.NativeCleanup, result.Attempt, result.Components, result.CleanupFailure, result.NativeOwnershipWarnings, result.Settlement); err != nil {
		return err
	}
	return validateOutcome(result.Status, result.TerminalExitCode, result.Cancelled, result.Failure, result.CollectionFailure, result.CleanupFailure, result.Components)
}

func validateNativeCleanup(results []v1.NativeCleanupResult, attempt string, components []v1.ComponentResult, failure string, warnings []v1.NativeOwnershipWarning, settlement *v1.ConsumerSettlement) error {
	// The enclosing result reports current fences independently of worst native history.
	reported := settlement != nil && settlement.Validate() == nil && settlement.Attempt == attempt
	seen := map[string]bool{}
	names := map[string]bool{}
	for _, c := range components {
		names[c.Name] = true
	}
	for _, r := range results {
		if r.Validate() != nil || r.Attempt != attempt || !names[r.Component] || seen[r.Component] || r.FencesResources(warnings) && failure == "" && !reported {
			return responseError()
		}
		seen[r.Component] = true
	}
	return nil
}
