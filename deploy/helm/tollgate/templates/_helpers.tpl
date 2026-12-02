{{- define "tollgate.secretName" -}}
{{- if .Values.existingSecret -}}{{ .Values.existingSecret }}{{- else -}}tollgate-secrets{{- end -}}
{{- end -}}

{{- define "tollgate.image" -}}
{{- $root := index . 0 -}}
{{- $c := index . 1 -}}
{{- if $root.Values.image.registry -}}{{ $root.Values.image.registry }}/{{ $c.image }}:{{ $root.Values.image.tag }}{{- else -}}{{ $c.image }}:{{ $root.Values.image.tag }}{{- end -}}
{{- end -}}

{{- define "tollgate.labels" -}}
app.kubernetes.io/part-of: tollgate
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}
