{{- define "kube-pulse.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "kube-pulse.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Same labels as selectorLabels, as a comma-separated label selector. */}}
{{- define "kube-pulse.peerSelector" -}}
{{- include "kube-pulse.selectorLabels" . | replace ": " "=" | replace "\n" "," -}}
{{- end -}}

{{- define "kube-pulse.labels" -}}
{{ include "kube-pulse.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "kube-pulse.image" -}}
{{- if .Values.image.digest -}}
{{- if not (regexMatch "^sha256:[a-f0-9]{64}$" .Values.image.digest) -}}
{{- fail "image.digest must look like sha256:<64 hex>" -}}
{{- end -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}
{{- end -}}

{{- define "kube-pulse.issuersYAML" -}}
{{- if and (not .Values.issuers) (not (.Values.invite).enabled) -}}
{{- fail "issuers: at least one trusted OIDC issuer is required (or set invite.enabled)" -}}
{{- end -}}
{{- range .Values.issuers -}}
{{- if and (hasKey . "dpop") (not (has .dpop (list "required" "optional"))) -}}
{{- fail (printf "issuers: dpop of %v must be required or optional (omit for required)" .name) -}}
{{- end -}}
{{- end -}}
{{- dict "issuers" .Values.issuers | toYaml -}}
{{- end -}}

{{/* Invitations need the enrollment CA: fail early with a hint. */}}
{{- define "kube-pulse.requireInvite" -}}
{{- if and (.Values.invite).enabled (not .Values.enrollCA.secretName) -}}
{{- fail "invite.enabled needs enrollCA.secretName (the enrollment CA signs the device certificates)" -}}
{{- end -}}
{{- end -}}

{{/*
"true" if the agent should read the usage of the nodes (metrics.enabled,
default true); otherwise empty. Only true or false are allowed.
*/}}
{{- define "kube-pulse.nodeMetrics" -}}
{{- if and (not (kindIs "invalid" .Values.metrics)) (not (kindIs "map" .Values.metrics)) -}}
{{- fail "metrics must be a block, e.g. metrics: {enabled: false}" -}}
{{- end -}}
{{- $enabled := dig "enabled" true (.Values.metrics | default dict) -}}
{{- if not (kindIs "bool" $enabled) -}}
{{- fail "metrics.enabled must be true or false (without quotes)" -}}
{{- end -}}
{{- if $enabled -}}true{{- end -}}
{{- end -}}

{{/*
Mode of the kubelet check for KUBE_PULSE_KUBELET_CERTS: off (switch off),
no-egress (switch on, NetworkPolicy on, nodeCIDRs empty: the policy blocks the
nodes) or on. Only true or false are allowed as the switch.
*/}}
{{- define "kube-pulse.kubeletCerts" -}}
{{- if and (not (kindIs "invalid" .Values.certificates)) (not (kindIs "map" .Values.certificates)) -}}
{{- fail "certificates must be a block, e.g. certificates: {kubelet: false}" -}}
{{- end -}}
{{- $on := dig "kubelet" true (.Values.certificates | default dict) -}}
{{- if not (kindIs "bool" $on) -}}
{{- fail "certificates.kubelet must be true or false (without quotes)" -}}
{{- end -}}
{{- if not $on -}}off
{{- else if and .Values.networkPolicy.enabled (not .Values.networkPolicy.nodeCIDRs) -}}no-egress
{{- else -}}on
{{- end -}}
{{- end -}}
