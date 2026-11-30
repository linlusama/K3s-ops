package api

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

type applicationVerifiedDeployment struct {
	ReleaseID  string    `json:"releaseId"`
	Image      string    `json:"image"`
	VerifiedAt time.Time `json:"verifiedAt"`
}

// Creation records remain visible before a controller or Pod exists. Return only
// presentation metadata; environment values and Jenkins credentials stay private.
type applicationRecord struct {
	ApplicationType    string                         `json:"applicationType,omitempty"`
	Type               string                         `json:"type"`
	Namespace          string                         `json:"namespace"`
	Environment        string                         `json:"environment"`
	Kind               string                         `json:"kind"`
	Name               string                         `json:"name"`
	Business           string                         `json:"business"`
	JobID              string                         `json:"jobId"`
	JenkinsJob         string                         `json:"jenkinsJob,omitempty"`
	State              jobstore.State                 `json:"state"`
	Publish            bool                           `json:"publish"`
	Result             string                         `json:"result,omitempty"`
	Image              string                         `json:"image,omitempty"`
	CreatedAt          time.Time                      `json:"createdAt"`
	UpdatedAt          time.Time                      `json:"updatedAt"`
	VerifiedDeployment *applicationVerifiedDeployment `json:"verifiedDeployment,omitempty"`
}

// Creation can fail before its Git build resolves an image. A later verified
// deployment still proves recovery; retain the failed attempt instead of
// rewriting history or treating arbitrary healthy Pods as successful creation.
func (s *Server) verifiedApplicationDeployment(j *jobstore.Job, history []releases.Record) *applicationVerifiedDeployment {
	if j.Type != "application-create" || !failedApplicationAttempt(j.State) {
		return nil
	}
	kind, name := splitTarget(j.Target)
	job, _ := j.Params["jenkinsJob"].(string)
	if kind != "deployment" || job == "" {
		return nil
	}
	var found *applicationVerifiedDeployment
	for _, r := range history {
		if r.BuildOnly || r.Status.Phase != "success" || r.FinishedAt == nil || !r.FinishedAt.After(j.UpdatedAt) || normalizeJobPath(r.Job) != normalizeJobPath(job) || !s.allowedRelease(r) {
			continue
		}
		for _, target := range r.After {
			if target.Namespace != j.Namespace || target.Name != name || !target.Ready {
				continue
			}
			parts := strings.Split(target.Image, "@")
			if len(parts) != 2 || parts[0] == "" || !digestRE.MatchString(parts[1]) {
				continue
			}
			if found == nil || r.FinishedAt.After(found.VerifiedAt) {
				found = &applicationVerifiedDeployment{ReleaseID: r.ID, Image: target.Image, VerifiedAt: *r.FinishedAt}
			}
		}
	}
	return found
}

func failedApplicationAttempt(state jobstore.State) bool {
	return state == jobstore.StateFailedPreflight || state == jobstore.StateFailedExecute || state == jobstore.StateFailedVerify || state == jobstore.StatePartial
}

func (s *Server) handleApplicationRecords(c *gin.Context) {
	s = s.forRequest(c)
	rows := []applicationRecord{}
	history := []releases.Record{}
	if s.releases != nil {
		history = s.releases.List()
	}
	if s.jobs != nil {
		for _, j := range s.jobs.LatestTargets("", func(j *jobstore.Job) bool {
			return (j.Type == "application-create" || j.Type == "application-config" || (j.Type == "application-delete" && j.State == jobstore.StateSucceeded || j.Type == "application-migrate" && j.Params["cutover"] == true)) && s.allowedTask(j)
		}) {
			if j.Type == "application-delete" || j.Type == "application-migrate" {
				continue
			}
			kind, name := splitTarget(j.Target)
			if (kind != "deployment" && kind != "statefulset") || j.Namespace == "" || name == "" {
				continue
			}
			s.resolveApplicationJobLocation(j)
			business, _ := j.Params["business"].(string)
			job, _ := j.Params["jenkinsJob"].(string)
			publish, _ := j.Params["publish"].(bool)
			image, _ := j.Params["image"].(string)
			rows = append(rows, applicationRecord{ApplicationType: s.applicationType(j.Namespace, kind, name), Type: j.Type, Namespace: j.Namespace, Environment: s.reg.ResolveNamespace(j.Namespace), Kind: kind, Name: name, Business: business, JobID: j.ID, JenkinsJob: job, State: j.State, Publish: publish, Result: j.Result, Image: image, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, VerifiedDeployment: s.verifiedApplicationDeployment(j, history)})
		}
	}
	s.OK(c, rows)
}
