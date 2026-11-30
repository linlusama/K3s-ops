package main
import("encoding/json";"os";"k3s-ops/backend/internal/appdeploy")
func main(){json.NewEncoder(os.Stdout).Encode(map[string]string{"parameter":appdeploy.FrontendNodeParameter(""),"scripted":appdeploy.FrontendNodeStage(true),"declarative":appdeploy.FrontendNodeStage(false)})}
