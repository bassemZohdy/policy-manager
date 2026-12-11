// A build of etcd from its published modules, for the test of the operator
// against a real Kubernetes API server (operator/kubernetes_test.go). It is
// a module of its own, so that etcd is no dependency of the product:
//
//	cd operator/testdata/etcd && go build -o /tmp/etcd .
//	PM_TEST_ETCD=/tmp/etcd PM_TEST_KUBE_APISERVER=/path/to/kube-apiserver go test ./operator/
package main

import (
	"os"

	"go.etcd.io/etcd/server/v3/etcdmain"
)

func main() { etcdmain.Main(os.Args) }
