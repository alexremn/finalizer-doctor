# The README demo. Recorded with https://github.com/charmbracelet/vhs against a
# throwaway cluster (it breaks API discovery on purpose), in an image that adds
# kubectl and a linux kubectl-finalizer_doctor to ghcr.io/charmbracelet/vhs:
#   docker run --rm -v "$PWD":/vhs -v <kubeconfig>:/root/.kube/config:ro <image> demo.tape
# The hidden setup is hack/demo.sh: a dead aggregated APIService, then a
# namespace deletion that hangs on it.
Output demo.gif
Set Shell "bash"
Set FontSize 16
Set Width 1300
Set Height 470
Set Theme "GitHub Dark"
Set TypingSpeed 35ms
Set Padding 20
Hide
Type `export PS1='$ ' && cd /tmp` Enter
Type `echo '{"apiVersion":"apiregistration.k8s.io/v1","kind":"APIService","metadata":{"name":"v1beta1.metrics.example.com"},"spec":{"group":"metrics.example.com","version":"v1beta1","groupPriorityMinimum":100,"versionPriority":100,"service":{"name":"nonexistent","namespace":"kube-system"},"insecureSkipTLSVerify":true}}' | kubectl apply -f - >/dev/null` Enter
Type `kubectl wait --for=condition=Available=False apiservice/v1beta1.metrics.example.com --timeout=90s >/dev/null && kubectl create ns payments-preview >/dev/null && kubectl delete ns payments-preview --wait=false >/dev/null` Enter
Type `kubectl wait --for=condition=NamespaceDeletionDiscoveryFailure ns/payments-preview --timeout=120s >/dev/null && sleep 2 && clear && echo SETUP "DONE"` Enter
Wait+Screen@180s /SETUP DONE/
Type "clear" Enter
Sleep 500ms
Show
Type "kubectl delete namespace payments-preview --timeout=5s" Sleep 300ms Enter
Wait+Screen@30s /timed out/
Sleep 1500ms
Type "kubectl get namespace payments-preview" Sleep 300ms Enter
Sleep 2500ms
Type "kubectl finalizer-doctor ns/payments-preview" Sleep 400ms Enter
Wait+Screen@60s /to apply:/
Sleep 6s
Type "clear" Enter
Type "kubectl finalizer-doctor ns/payments-preview --apply" Sleep 400ms Enter
Wait+Screen@60s /Type the resource name/
Sleep 2500ms
Type "payments-preview" Sleep 600ms Enter
Wait+Screen@60s /applied:/
Sleep 2500ms
Type "kubectl get namespace payments-preview" Sleep 300ms Enter
Sleep 4s
