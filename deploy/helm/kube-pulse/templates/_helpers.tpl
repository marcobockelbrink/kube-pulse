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
