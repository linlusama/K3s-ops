package api

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

// Exact method + registered route templates. New protected endpoints are denied
// until assigned a policy; page access never grants write capabilities by itself.
type routePolicy struct {
	Pages      []string
	Capability string
}

var accessPolicies = map[string]routePolicy{
	"GET /namespaces/:ns/directory/:kind/:name":                                             {[]string{"entries"}, "entries.write"},
	"PUT /namespaces/:ns/directory/:kind/:name":                                             {[]string{"entries"}, "entries.write"},
	"GET /release-records":                                                                  {[]string{"operations", "applications"}, "release-records.read"},
	"POST /release-records":                                                                 {[]string{"operations", "applications"}, "release-records.write"},
	"GET /release-records/jobs":                                                             {[]string{"operations", "applications"}, "release-records.read"},
	"GET /release-records/build":                                                            {[]string{"operations", "applications"}, "release-records.read"},
	"POST /release-records/sql-audit":                                                       {[]string{"operations", "applications"}, "release-records.write"},
	"GET /release-records/:id":                                                              {[]string{"operations", "applications"}, "release-records.read"},
	"PUT /release-records/:id":                                                              {[]string{"operations", "applications"}, "release-records.write"},
	"POST /release-records/:id/sync":                                                        {[]string{"operations", "applications"}, "release-records.write"},
	"GET /release-records/:id/versions/:version":                                            {[]string{"operations", "applications"}, "release-records.read"},
	"GET /release-records/:id/projects/:project/console":                                    {[]string{"operations", "applications"}, "release-records.read"},
	"GET /jobs/:id/jenkins-console":                                                         {[]string{"operations", "applications"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/release-context":                                            {[]string{"applications"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/releases/:id/console":                                       {[]string{"operations", "applications"}, "jenkins.read"},
	"GET /namespaces/:ns/workloads/:kind/:name/resources":                                   {[]string{"applications", "workloads"}, ""},
	"GET /namespaces/:ns/workloads/:kind/:name/nodeport-mappings":                           {[]string{"applications"}, ""},
	"POST /namespaces/:ns/workloads/:kind/:name/nodeport-mappings":                          {[]string{"applications"}, "applications.configure"},
	"DELETE /namespaces/:ns/workloads/:kind/:name/nodeport-mappings/:service":               {[]string{"applications"}, "applications.configure"},
	"POST /namespaces/:ns/workloads/:kind/:name/resource-plans":                             {[]string{"applications", "workloads"}, "applications.configure"},
	"POST /namespaces/:ns/workloads/:kind/:name/resource-changes":                           {[]string{"applications", "workloads"}, "applications.configure"},
	"GET /namespaces/:ns/workloads/:kind/:name/scheduling":                                  {[]string{"applications"}, ""},
	"POST /namespaces/:ns/workloads/:kind/:name/scheduling-plans":                           {[]string{"applications"}, "applications.configure"},
	"POST /namespaces/:ns/workloads/:kind/:name/scheduling-changes":                         {[]string{"applications"}, "applications.configure"},
	"GET /namespaces/:ns/workloads/:kind/:name/scheduling-changes/:changeId":                {[]string{"applications"}, ""},
	"POST /namespaces/:ns/workloads/:kind/:name/scheduling-changes/:changeId/stop-waiting":  {[]string{"applications"}, "applications.configure"},
	"GET /namespaces/:ns/workloads/:kind/:name/environment":                                 {[]string{"applications", "workloads"}, "config.read"},
	"GET /namespaces/:ns/workloads/:kind/:name/files":                                       {[]string{"applications"}, "config.read"},
	"GET /namespaces/:ns/workloads/:kind/:name/files/:fileId":                               {[]string{"applications"}, "config.read"},
	"POST /namespaces/:ns/workloads/:kind/:name/files/:fileId/reveal":                       {[]string{"applications"}, "secrets.reveal"},
	"GET /namespaces/:ns/workloads/:kind/:name/kubernetes-access":                           {[]string{"applications", "workloads"}, "config.read"},
	"POST /namespaces/:ns/workloads/:kind/:name/environment-plans":                          {[]string{"applications", "workloads"}, "applications.configure"},
	"POST /namespaces/:ns/workloads/:kind/:name/environment-changes":                        {[]string{"applications", "workloads"}, "applications.configure"},
	"GET /namespaces/:ns/workloads/:kind/:name/environment-changes/:changeId":               {[]string{"applications", "workloads"}, "config.read"},
	"POST /namespaces/:ns/workloads/:kind/:name/environment-changes/:changeId/stop-waiting": {[]string{"applications", "workloads"}, "applications.configure"},
	"POST /namespaces/:ns/workloads/:kind/:name/pods/:pod/deletions":                        {[]string{"applications", "workloads"}, "pods.delete"},
	"POST /namespaces/:ns/workloads/:kind/:name/pods/:pod/restarts":                         {[]string{"applications", "workloads"}, "pods.restart"},
	"POST /namespaces/:ns/workloads/:kind/:name/power":                                      {[]string{"applications", "workloads"}, "applications.stop"},
	"GET /clusters/:cid/environments/:envId/information":                                    {[]string{"environments"}, "env.write"},
	"PUT /clusters/:cid/environments/:envId/information":                                    {[]string{"environments"}, "env.write"},
	"GET /clusters/:cid/namespace-information/:ns":                                          {[]string{"environments"}, "env.write"},
	"PUT /clusters/:cid/namespace-information/:ns":                                          {[]string{"environments"}, "env.write"},
	"GET /namespaces/:ns/applications/:kind/:name/business-group":                           {[]string{"applications"}, "catalog.write"},
	"PUT /namespaces/:ns/applications/:kind/:name/business-group":                           {[]string{"applications"}, "catalog.write"},
	"GET /clusters/:cid/observability/log-sources":                                          {[]string{"observability"}, "logs.read"},
	"GET /clusters/:cid/observability/logs":                                                 {[]string{"observability"}, "logs.read"},
	"GET /clusters/:cid/observability/logs/export":                                          {[]string{"observability"}, "logs.read"},
	"GET /clusters/:cid/observability/overview":                                             {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/services":                                                {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/service":                                                 {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/traces":                                                  {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/endpoints":                                               {[]string{"observability"}, ""},
	"POST /clusters/:cid/skywalking/endpoint-metrics":                                       {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/trace":                                                   {[]string{"observability"}, ""},
	"GET /clusters/:cid/skywalking/alarms":                                                  {[]string{"observability"}, ""},
	"GET /namespaces/:ns/applications/:kind/:name/identity":                                 {[]string{"applications"}, ""},
	"PUT /namespaces/:ns/applications/:kind/:name/identity":                                 {[]string{"applications"}, "applications.rename"},
	"POST /namespaces/:ns/applications/:kind/:name/migration-plans":                         {[]string{"applications"}, "applications.migrate"},
	"POST /namespaces/:ns/applications/:kind/:name/migrations":                              {[]string{"applications"}, "applications.migrate"},
	"POST /namespaces/:ns/applications/:kind/:name/deletion-plans":                          {[]string{"applications"}, "applications.delete"},
	"POST /namespaces/:ns/applications/:kind/:name/deletions":                               {[]string{"applications"}, "applications.delete"},
	"GET /namespaces/:ns/applications/:kind/:name/publish-configuration":                    {[]string{"applications"}, "jenkins.read"},
	"POST /namespaces/:ns/applications/:kind/:name/publish-configuration-plans":             {[]string{"applications"}, "applications.configure"},
	"POST /namespaces/:ns/applications/:kind/:name/publish-configuration-changes":           {[]string{"applications"}, "applications.configure"},
	"GET /namespaces/:ns/applications/:kind/:name/configuration":                            {[]string{"applications"}, ""},
	"GET /namespaces/:ns/applications/:kind/:name/backend-interfaces":                       {[]string{"applications"}, ""},
	"GET /namespaces/:ns/applications/:kind/:name/history":                                  {[]string{"applications"}, ""},
	"GET /namespaces/:ns/applications/:kind/:name/history/builds/:number/console":           {[]string{"applications"}, "jenkins.read"},
	"POST /namespaces/:ns/applications/:kind/:name/configuration-plans":                     {[]string{"applications"}, "applications.configure"},
	"POST /namespaces/:ns/applications/:kind/:name/configuration-changes":                   {[]string{"applications"}, "applications.configure"},
	"GET /clusters/:cid/application-deployments":                                            {[]string{"applications"}, ""},
	"GET /namespaces/:ns/gateway-routes":                                                    {[]string{"ingresses"}, ""},
	"POST /namespaces/:ns/gateway-route-plans":                                              {[]string{"ingresses"}, "ingress.write"},
	"POST /namespaces/:ns/gateway-route-changes":                                            {[]string{"ingresses"}, "ingress.write"},
	"GET /clusters/:cid/application-deployments/options":                                    {[]string{"applications"}, "applications.create"},
	"POST /clusters/:cid/application-deployments/environment-requirements":                  {[]string{"applications"}, "applications.create"},
	"POST /clusters/:cid/application-deployments/plans":                                     {[]string{"applications"}, "applications.create"},
	"POST /clusters/:cid/application-deployments":                                           {[]string{"applications"}, "applications.create"},
	"DELETE /auth/logout":                                                                   {[]string{"@authenticated"}, ""},
	"GET /auth/me":                                                                          {[]string{"@authenticated"}, ""},
	"GET /search":                                                                           {[]string{"search"}, ""},
	"GET /access":                                                                           {[]string{"access"}, "access.manage"},
	"POST /access/users":                                                                    {[]string{"access"}, "access.manage"},
	"PUT /access/users/:name":                                                               {[]string{"access"}, "access.manage"},
	"DELETE /access/users/:name":                                                            {[]string{"access"}, "access.manage"},
	"POST /access/roles":                                                                    {[]string{"access"}, "access.manage"},
	"PUT /access/roles/:id":                                                                 {[]string{"access"}, "access.manage"},
	"DELETE /access/roles/:id":                                                              {[]string{"access"}, "access.manage"},
	"GET /clusters":                                                                         {[]string{"@anypage"}, ""},
	"GET /clusters/:cid/overview":                                                           {[]string{"overview"}, ""},
	"GET /clusters/:cid/health/components":                                                  {[]string{"overview", "observability"}, ""},
	"GET /clusters/:cid/sync-status":                                                        {[]string{"@anypage"}, ""},
	"GET /clusters/:cid/metrics/usage":                                                      {[]string{"overview", "observability", "nodes"}, ""},
	"GET /clusters/:cid/events/timeline":                                                    {[]string{"overview", "observability"}, ""},
	"GET /clusters/:cid/persistentvolumes":                                                  {[]string{"storage"}, ""},
	"GET /clusters/:cid/storageclasses":                                                     {[]string{"storage"}, ""},
	"GET /clusters/:cid/nodes":                                                              {[]string{"nodes", "observability"}, ""},
	"GET /clusters/:cid/nodes/:name":                                                        {[]string{"nodes"}, ""},
	"POST /clusters/:cid/nodes/:name/cordon":                                                {[]string{"nodes"}, "node.write"},
	"POST /clusters/:cid/nodes/:name/uncordon":                                              {[]string{"nodes"}, "node.write"},
	"GET /clusters/:cid/nodes/:name/drain-plan":                                             {[]string{"nodes"}, "node.write"},
	"POST /clusters/:cid/nodes/:name/drain":                                                 {[]string{"nodes"}, "node.write"},
	"POST /clusters/:cid/nodes/:name/retire":                                                {[]string{"nodes"}, "node.write"},
	"POST /clusters/:cid/node-joins/preflight":                                              {[]string{"nodes"}, "node.join"},
	"POST /clusters/:cid/node-joins":                                                        {[]string{"nodes"}, "node.join"},
	"GET /clusters/:cid/metrics/history":                                                    {[]string{"observability", "overview"}, ""},
	"GET /clusters/:cid/alerts":                                                             {[]string{"observability", "overview"}, ""},
	"GET /clusters/:cid/nacos/instances":                                                    {[]string{"nacos"}, ""},
	"GET /clusters/:cid/nacos/:inst/namespaces":                                             {[]string{"nacos"}, ""},
	"GET /clusters/:cid/nacos/:inst/configs":                                                {[]string{"nacos"}, ""},
	"GET /clusters/:cid/nacos/:inst/config":                                                 {[]string{"nacos"}, "nacos.read"},
	"POST /clusters/:cid/nacos/publish":                                                     {[]string{"nacos"}, "nacos.write"},
	"GET /clusters/:cid/middleware/health":                                                  {[]string{"overview", "observability"}, ""},
	"GET /clusters/:cid/harbor/status":                                                      {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/harbor/projects":                                                    {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/harbor/repositories":                                                {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/harbor/tags":                                                        {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/prometheus/status":                                                  {[]string{"observability"}, ""},
	"GET /clusters/:cid/prometheus/query":                                                   {[]string{"observability"}, ""},
	"GET /clusters/:cid/node-assets":                                                        {[]string{"nodes"}, ""},
	"GET /clusters/:cid/plugins":                                                            {[]string{"settings"}, ""},
	"GET /clusters/:cid/exposed-endpoints":                                                  {[]string{"entries", "applications"}, ""},
	"GET /namespaces/:ns/workloads":                                                         {[]string{"applications", "workloads", "overview"}, ""},
	"GET /namespaces/:ns/workloads/:kind/:name":                                             {[]string{"applications", "workloads", "overview"}, ""},
	"GET /namespaces/:ns/pods/:pod":                                                         {[]string{"applications", "workloads", "overview", "observability"}, ""},
	"GET /namespaces/:ns/pods/:pod/logs":                                                    {[]string{"applications", "workloads", "overview", "observability"}, "logs.read"},
	"GET /namespaces/:ns/pods/:pod/logs/stream":                                             {[]string{"applications", "workloads", "overview", "observability"}, "logs.read"},
	"GET /namespaces/:ns/services":                                                          {[]string{"network", "applications", "entries"}, ""},
	"GET /namespaces/:ns/ingresses":                                                         {[]string{"network", "applications", "entries"}, ""},
	"GET /namespaces/:ns/pvcs":                                                              {[]string{"storage", "workloads", "applications"}, ""},
	"GET /namespaces/:ns/configmaps":                                                        {[]string{"config", "applications"}, ""},
	"GET /namespaces/:ns/configmaps/:name":                                                  {[]string{"config", "applications"}, "config.read"},
	"GET /namespaces/:ns/secrets":                                                           {[]string{"config"}, ""},
	"GET /namespaces/:ns/secrets/:name":                                                     {[]string{"config"}, "secrets.read"},
	"POST /namespaces/:ns/secrets/:name/keys/:key/reveal":                                   {[]string{"config"}, "secrets.reveal"},
	"GET /namespaces/:ns/events":                                                            {[]string{"observability", "applications", "workloads", "overview"}, ""},
	"POST /namespaces/:ns/workloads/:kind/:name/scale-plans":                                {[]string{"workloads"}, "scale.plan"},
	"POST /namespaces/:ns/workloads/:kind/:name/scale":                                      {[]string{"workloads"}, "scale.execute"},
	"GET /namespaces/:ns/statefulsets/:name/maint-plan":                                     {[]string{"workloads"}, "sts.maintain"},
	"POST /namespaces/:ns/statefulsets/:name/restart":                                       {[]string{"workloads"}, "sts.maintain"},
	"POST /namespaces/:ns/configmaps/:name/preview":                                         {[]string{"config"}, "config.write"},
	"POST /namespaces/:ns/configmaps/:name/changes":                                         {[]string{"config"}, "config.write"},
	"GET /environments":                                                                     {[]string{"@anypage"}, ""},
	"GET /namespaces":                                                                       {[]string{"@anypage"}, ""},
	"POST /clusters/:cid/environment-plans":                                                 {[]string{"environments"}, "env.plan"},
	"POST /clusters/:cid/environments":                                                      {[]string{"environments"}, "env.write"},
	"POST /clusters/:cid/environments/:envId/freeze":                                        {[]string{"environments"}, "env.write"},
	"POST /clusters/:cid/environments/:envId/unfreeze":                                      {[]string{"environments"}, "env.write"},
	"GET /jobs":             {[]string{"operations"}, ""},
	"GET /jobs/:id":         {[]string{"operations", "applications", "nodes", "workloads", "config", "nacos", "ingresses", "environments"}, ""},
	"POST /jobs/:id/cancel": {[]string{"operations", "applications"}, "job.control"},
	"POST /clusters/:cid/jenkins/releases/:id/cancel": {[]string{"applications", "operations"}, "jenkins.read"},
	"POST /jobs/:id/retry":                            {[]string{"operations"}, "job.control"},
	"POST /jobs/:id/rollback":                         {[]string{"operations"}, "job.control"},
	"GET /audit":                                      {[]string{"operations"}, "audit.read"},
	"GET /catalog":                                    {[]string{"@anypage"}, ""},
	"PUT /catalog":                                    {[]string{"settings"}, "catalog.write"},
	"GET /clusters/:cid/jenkins/status":               {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/jobs":                 {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/params":               {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/release-status":       {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/releases":             {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/releases/:id":         {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"GET /clusters/:cid/jenkins/rollback-options":     {[]string{"applications", "operations", "overview", "entries", "settings"}, "jenkins.read"},
	"POST /clusters/:cid/jenkins/rollback":            {[]string{"applications"}, "jenkins.rollback"},
	"POST /clusters/:cid/jenkins/trigger":             {[]string{"applications"}, "jenkins.trigger"},
	"POST /jobs/:id/approve":                          {[]string{"operations"}, "approve"},
	"POST /jobs/:id/reject":                           {[]string{"operations"}, "approve"},
}

func (s *Server) allowedPage(user string, pages []string) bool {
	return allowsPage(s.auth.Permissions(user), pages)
}

func allowsPage(perms, pages []string) bool {
	for _, p := range pages {
		if p == "@authenticated" {
			return true
		}
		for _, v := range perms {
			if (p == "@anypage" && strings.HasPrefix(v, "page.")) || v == "page."+p {
				return true
			}
		}
	}
	return false
}
func (s *Server) pageAuthorization() gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.Request.Method + " " + strings.TrimPrefix(c.FullPath(), "/api/v1")
		policy, ok := accessPolicies[key]
		if !ok || !s.allowedPage(actor(c), policy.Pages) || (policy.Capability != "" && !s.auth.Can(actor(c), policy.Capability)) {
			Fail(c, http.StatusForbidden, "当前账号无权访问此功能，请联系管理员调整角色权限")
			c.Abort()
			return
		}
		c.Next()
	}
}
