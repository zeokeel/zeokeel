{{- define "zeokeel.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "zeokeel.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else if contains (include "zeokeel.name" .) .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "zeokeel.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "zeokeel.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zeokeel.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "zeokeel.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "zeokeel.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "zeokeel.image" -}}
{{- $tag := default (printf "v%s" .Chart.AppVersion) .Values.image.tag -}}
{{- if .Values.runtime.sandbox.enabled -}}
{{- $tag = printf "%s%s" $tag .Values.runtime.sandbox.tagSuffix -}}
{{- end -}}
{{- if and .Values.image.digest (not .Values.runtime.sandbox.enabled) -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end -}}
{{- end -}}

{{- define "zeokeel.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "zeokeel.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "zeokeel.secretName" -}}
{{- required "必须设置 existingSecret（含 kek、runtime_pw、migrator_pw）" .Values.existingSecret -}}
{{- end -}}

{{- define "zeokeel.filesPVC" -}}
{{- default (printf "%s-files" (include "zeokeel.fullname" .)) .Values.persistence.existingClaim -}}
{{- end -}}

{{/* 容器与 Pod 的安全上下文：默认 distroless nonroot（uid 65532），根文件系统只读；
     runtime.sandbox.enabled=true 时改用 sandbox 镜像：root 启动、只加沙箱所需 capability、seccomp/AppArmor 不限制（ADR-189） */}}
{{- define "zeokeel.podSecurityContext" -}}
{{- if .Values.runtime.sandbox.enabled -}}
runAsUser: 0
runAsGroup: 0
seccompProfile:
  type: Unconfined
appArmorProfile:
  type: Unconfined
{{- else -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}
{{- end -}}

{{- define "zeokeel.containerSecurityContext" -}}
readOnlyRootFilesystem: true
{{- if .Values.runtime.sandbox.enabled }}
privileged: false
capabilities:
  drop: [ALL]
  add: [SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL, NET_ADMIN]
{{- else }}
allowPrivilegeEscalation: false
capabilities:
  drop: [ALL]
{{- end }}
{{- end -}}

{{/* 挂载配置、Secret、附件卷与 /tmp */}}
{{- define "zeokeel.volumeMounts" -}}
- name: config
  mountPath: /etc/zeokeel
  readOnly: true
- name: secrets
  mountPath: /run/secrets/zeokeel
  readOnly: true
- name: tmp
  mountPath: /tmp
{{- if and (eq (toString .Values.config.files.backend) "local") .Values.persistence.enabled }}
- name: files
  mountPath: {{ .Values.config.files.local.dir }}
{{- end }}
{{- if .Values.runtime.sandbox.enabled }}
- name: users
  mountPath: /var/lib/zeokeel/users
{{- end }}
{{- end -}}

{{- define "zeokeel.volumes" -}}
- name: config
  configMap:
    name: {{ include "zeokeel.fullname" . }}
- name: secrets
  secret:
    secretName: {{ include "zeokeel.secretName" . }}
    defaultMode: 0440
    items:
      - {key: kek, path: kek}
      - {key: runtime_pw, path: runtime_pw}
      - {key: migrator_pw, path: migrator_pw}
- name: tmp
  emptyDir: {}
{{- if and (eq (toString .Values.config.files.backend) "local") .Values.persistence.enabled }}
- name: files
  persistentVolumeClaim:
    claimName: {{ include "zeokeel.filesPVC" . }}
{{- end }}
{{- if .Values.runtime.sandbox.enabled }}
{{- /* 用户工作区（runtime.users_dir）：ReadWriteOnce 即可——沙箱会话固定在创建它的实例上 */}}
- name: users
  {{- if .Values.runtime.sandbox.usersClaim }}
  persistentVolumeClaim:
    claimName: {{ .Values.runtime.sandbox.usersClaim }}
  {{- else }}
  emptyDir: {}
  {{- end }}
{{- end }}
{{- end -}}
