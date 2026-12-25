{{/* Names and labels */}}
{{- define "unstick.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "unstick.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/* Labels that pick the hub's pods (Deployment and migration job alike); a NetworkPolicy uses exactly these. */}}
{{- define "unstick.selectorLabels" -}}
app.kubernetes.io/name: {{ include "unstick.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "unstick.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "unstick.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "unstick.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "unstick.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* The image to run. Refuses to render without an explicit tag or digest. */}}
{{- define "unstick.image" -}}
{{- if and .Values.image.digest .Values.image.tag -}}
{{ fail "set image.tag OR image.digest, not both (the digest would silently win)" }}
{{- else if eq .Values.image.tag "latest" -}}
{{ fail "image.tag=latest is not a version: name the commit (sha-<commit>) or a digest" }}
{{- else if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else if .Values.image.tag -}}
{{ .Values.image.repository }}:{{ .Values.image.tag }}
{{- else -}}
{{ fail "set image.tag (for example sha-<commit>) or image.digest: there is no default image version" }}
{{- end -}}
{{- end }}

{{/* Mistakes that must stop a render instead of producing a hub that is open, unreachable or without a database. */}}
{{- define "unstick.validate" -}}
{{- if not .Values.database.existingSecret }}
{{- fail "set database.existingSecret: the name of a Secret (created beforehand) that holds the PostgreSQL connection URL" }}
{{- end }}
{{- if and (eq .Values.hub.registration "open") (not .Values.registerToken.existingSecret) (not .Values.hub.allowOpenSignup) }}
{{- fail "sign-up would be open to anyone: set registerToken.existingSecret (an invitation code), or hub.registration=closed (for a throw-away test only: hub.allowOpenSignup=true)" }}
{{- end }}
{{- if .Values.apns.enabled }}
{{- if not .Values.apns.existingSecret }}
{{- fail "apns.enabled needs apns.existingSecret: the Secret that holds the .p8 key (or set apns.enabled=false for a hub that only logs pushes)" }}
{{- end }}
{{- if or (not .Values.apns.keyId) (not .Values.apns.teamId) }}
{{- fail "apns.enabled needs apns.keyId and apns.teamId" }}
{{- end }}
{{- end }}
{{- if and .Values.ingress.enabled (not .Values.ingress.host) }}
{{- fail "ingress.enabled needs ingress.host" }}
{{- end }}
{{- if and .Values.httpRoute.enabled (not .Values.httpRoute.parentRefs) }}
{{- fail "httpRoute.enabled needs httpRoute.parentRefs (the Gateway to attach to)" }}
{{- end }}
{{- end }}

{{/* An env entry that reads one key of an existing Secret. Call with (dict "name" .. "secret" .. "key" ..). */}}
{{- define "unstick.secretEnv" -}}
- name: {{ .name }}
  valueFrom:
    secretKeyRef:
      name: {{ .secret }}
      key: {{ .key }}
{{- end }}

{{/* Container and pod hardening shared by the hub and the migration job (valid under the "restricted" Pod Security level). */}}
{{- define "unstick.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "unstick.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop:
    - ALL
{{- end }}
