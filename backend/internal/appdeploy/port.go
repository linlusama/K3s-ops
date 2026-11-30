package appdeploy

import "k8s.io/apimachinery/pkg/util/intstr"

func intPort(n int32) intstr.IntOrString { return intstr.FromInt32(n) }
