{{- define "seki.name" -}}
{{- $name := ternary .Release.Name (printf "%s-%s" .Release.Name .Chart.Name) (contains .Chart.Name .Release.Name) }}
{{- $name | trunc 50 | trimSuffix "-" }}
{{- end }}

{{- define "seki.pods" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "seki.labels" -}}
{{ include "seki.pods" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end }}

{{- /* seki.json: what the user wrote, and what the chart has to know. */ -}}
{{- define "seki.config" -}}
{{- $c := deepCopy .Values.config }}
{{- $_ := set $c "listen" (dict "rest" ":8080" "grpc" ":8081" "admin" ":9090") }}
{{- if not $c.drain }}{{ $_ := set $c "drain" "5s" }}{{ end }}
{{- if not (regexMatch "^[0-9]+s$" $c.drain) }}{{ fail "config.drain is in seconds here, such as 10s" }}{{ end }}
{{- if .Values.policies }}
  {{- if $c.control }}{{ fail "policies come from this chart or from config.control, not from both" }}{{ end }}
  {{- $files := list }}
  {{- range $name := keys .Values.policies | sortAlpha }}{{ $files = append $files (printf "policies/%s.json" $name) }}{{ end }}
  {{- $_ := set $c "policies" $files }}
{{- else if not $c.control }}{{ fail "needs policies or config.control" }}
{{- end }}
{{- if $c.control }}{{ $_ := set $c.control "snapshots" "/var/lib/seki" }}{{ end }}
{{- toPrettyJson $c }}
{{- end }}
