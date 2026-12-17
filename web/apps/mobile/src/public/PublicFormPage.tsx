import { useQuery } from '@tanstack/react-query'
import type { PublicApi, PublicFormInfo, PublicSubmitResult } from '@zeokeel/api-client'
import { createCel } from '@zeokeel/cel'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import {
  classifySubmitError,
  defaultUiSchema,
  fieldTypes,
  formSetup,
  type ObjectSchema,
  prepareUiSchema,
} from '@zeokeel/renderer'
import { copyText, errorText, getTimeZone, type PickerSource, PickerSourceProvider } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Button, Input, Toast } from 'antd-mobile'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'
import { usePublicApi } from './api.tsx'
import { codeError, failureKind, formValues, looksLikeEmail, statusPath } from './model.ts'
import { Icon, PublicLoading, PublicNotice, PublicShell } from './PublicShell.tsx'
import { startPoW } from './pow.ts'

const ajv = createAjv()
const NO_USER = { id: '', roles: [], departments: [] }
const timeZone = getTimeZone()

/** /p/:app/:form：公开表单页（第 12.13 节）。 */
export function PublicFormPage() {
  const { app = '', form = '' } = useParams()
  const api = usePublicApi()
  const { t } = useTranslation()
  const q = useQuery({
    queryKey: ['public-form', app, form],
    queryFn: ({ signal }) => api.form(app, form, signal),
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: 0,
  })
  useEffect(() => {
    if (q.data?.title) document.title = q.data.brand?.title ? `${q.data.title} - ${q.data.brand.title}` : q.data.title
  }, [q.data])
  if (q.isPending) {
    return (
      <PublicShell>
        <PublicLoading />
      </PublicShell>
    )
  }
  if (q.error) {
    const kind = failureKind(q.error)
    return (
      <PublicShell>
        {kind === 'notFound' ? (
          <PublicNotice icon="missing" title={t('publicForm.notFoundTitle')} desc={t('publicForm.notFoundDesc')} />
        ) : (
          <PublicNotice
            icon="error"
            title={t('publicForm.loadFailed')}
            desc={errorText(t, q.error)}
            action={
              <Button color="primary" fill="outline" onClick={() => void q.refetch()}>
                {t('publicForm.retry')}
              </Button>
            }
          />
        )}
      </PublicShell>
    )
  }
  return <PublicFormView info={q.data} api={api} reload={() => void q.refetch()} />
}

/** 表单信息已加载：已停止收集时显示说明，否则显示表单或提交结果。 */
export function PublicFormView({ info, api, reload }: { info: PublicFormInfo; api: PublicApi; reload: () => void }) {
  const { t } = useTranslation()
  const [result, setResult] = useState<PublicSubmitResult | null>(null)
  if (!info.open || !info.formToken) {
    return (
      <PublicShell brand={info.brand}>
        <PublicNotice icon="closed" title={t('publicForm.closedTitle')} desc={t('publicForm.closedDesc')} />
      </PublicShell>
    )
  }
  return (
    <PublicShell brand={info.brand}>
      {result ? (
        <SuccessView
          result={result}
          onAgain={() => {
            setResult(null)
            reload()
          }}
        />
      ) : (
        <FormBody key={info.formToken} info={info} api={api} onDone={setResult} onExpired={reload} />
      )}
    </PublicShell>
  )
}

function FormBody({
  info,
  api,
  onDone,
  onExpired,
}: {
  info: PublicFormInfo
  api: PublicApi
  onDone: (r: PublicSubmitResult) => void
  onExpired: () => void
}) {
  const { t } = useTranslation()
  const raw = info.schema as ObjectSchema
  // 公开表单没有用户上下文、字段不带 x-zeokeel-access：显式按可写处理（ADR-238）
  const setup = useMemo(() => formSetup(raw, { defaultAccess: 'write' }), [raw])
  const cel = useMemo(() => createCel({ timeZone }), [])
  const uischema = useMemo(() => {
    const ctx = { cel, user: NO_USER, types: fieldTypes(raw), now: () => new Date(), timeZone }
    try {
      return prepareUiSchema(info.uischema ?? defaultUiSchema(raw, setup.shape), raw, ctx)
    } catch {
      return prepareUiSchema(defaultUiSchema(raw, setup.shape), raw, ctx)
    }
  }, [info.uischema, raw, setup.shape, cel])
  const [data, setData] = useState<Record<string, unknown>>(setup.initial.data)
  const [showErrors, setShowErrors] = useState(false)
  const [serverErrors, setServerErrors] = useState<ErrorObject[]>([])
  const [focusRequest, setFocusRequest] = useState(0)
  const [busy, setBusy] = useState(false)
  const [expired, setExpired] = useState(false)
  const [honeypot, setHoneypot] = useState('')
  // 工作量证明：打开页面即在后台计算，提交时通常已完成
  const pow = useRef<Promise<string> | null>(null)
  const [powReady, setPowReady] = useState(info.antiSpam.proofOfWork <= 0)
  useEffect(() => {
    const job = startPoW(info.challenge ?? '', info.antiSpam.proofOfWork)
    pow.current = job.result
    job.result.then(
      () => setPowReady(true),
      () => {},
    )
    return job.cancel
  }, [info.challenge, info.antiSpam.proofOfWork])

  const emailMode = info.identity.mode === 'email'
  const emailField = info.identity.emailField ?? ''
  const [code, setCode] = useState('')
  const [codeToken, setCodeToken] = useState('')
  const [codeMsg, setCodeMsg] = useState<string | undefined>()

  const picker: PickerSource = useMemo(
    () => ({
      search: async () => [],
      resolve: async () => [],
      async upload(target, file, signal) {
        const r = await api.upload(info.app, info.form, {
          formToken: info.formToken ?? '',
          field: target.field,
          name: file.name,
          size: file.size,
          mime: file.type || 'application/octet-stream',
        })
        await api.put(r.uploadUrl, r.uploadToken, file, signal)
        return { id: r.ref, name: file.name }
      },
    }),
    [api, info.app, info.form, info.formToken],
  )

  if (expired) {
    return (
      <PublicNotice
        icon="closed"
        title={t('publicForm.expired')}
        action={
          <Button color="primary" onClick={onExpired}>
            {t('publicForm.refresh')}
          </Button>
        }
      />
    )
  }

  const submit = async () => {
    setShowErrors(true)
    setServerErrors([])
    if (formErrors(ajv, setup.schema, data).length > 0) {
      setFocusRequest((n) => n + 1)
      Toast.show({ content: t('publicForm.fixErrors') })
      return
    }
    if (emailMode && (!codeToken || code.trim() === '')) {
      setCodeMsg(t('publicForm.codeRequired'))
      return
    }
    setBusy(true)
    try {
      const nonce = pow.current ? await pow.current : '0'
      const r = await api.submit(info.app, info.form, {
        formToken: info.formToken ?? '',
        nonce,
        values: formValues(data),
        website: honeypot,
        ...(emailMode ? { code: code.trim(), codeToken } : {}),
      })
      window.scrollTo?.({ top: 0 })
      onDone(r)
    } catch (e) {
      const ce = codeError(e)
      if (ce) {
        setCodeMsg(ce)
        return
      }
      if (failureKind(e) === 'expired') {
        setExpired(true)
        return
      }
      const f = classifySubmitError(e)
      if (f.kind === 'validation' && f.errors.length > 0) {
        setServerErrors(f.errors)
        setFocusRequest((n) => n + 1)
      }
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="pf-form"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        void submit()
      }}
    >
      <header className="pf-head">
        <h1 className="pf-title">{info.title}</h1>
        {info.intro && <p className="pf-intro">{info.intro}</p>}
        <p className="pf-required-hint">{t('publicForm.requiredHint')}</p>
      </header>
      <PickerSourceProvider source={picker}>
        <MobileForm
          schema={setup.schema}
          uischema={uischema}
          data={data}
          onChange={setData}
          ajv={ajv}
          object=""
          errors={serverErrors}
          showErrors={showErrors}
          focusRequest={focusRequest}
        />
      </PickerSourceProvider>
      {info.antiSpam.honeypot && (
        // 蜜罐：对用户与屏幕阅读器都不可见，自动填表的程序会填写（ADR-086 第 4 条）
        <div className="pf-hp" aria-hidden="true">
          <label>
            {t('publicForm.honeypot')}
            <input
              name="website"
              tabIndex={-1}
              autoComplete="off"
              value={honeypot}
              onChange={(e) => setHoneypot(e.currentTarget.value)}
            />
          </label>
        </div>
      )}
      {emailMode && (
        <EmailCode
          email={typeof data[emailField] === 'string' ? (data[emailField] as string) : ''}
          code={code}
          setCode={(v) => {
            setCode(v)
            setCodeMsg(undefined)
          }}
          error={codeMsg}
          request={async (email) => {
            const r = await api.code(info.app, info.form, { formToken: info.formToken ?? '', email })
            setCodeToken(r.codeToken)
            setCodeMsg(undefined)
          }}
        />
      )}
      <div className="pf-actions">
        <Button type="submit" color="primary" block size="large" loading={busy} disabled={busy}>
          {busy
            ? powReady
              ? t('publicForm.submitting')
              : t('publicForm.preparing')
            : info.submitLabel || t('publicForm.submit')}
        </Button>
      </div>
    </form>
  )
}

/** 邮箱验证码：获取按钮带 60 秒倒计时。 */
function EmailCode({
  email,
  code,
  setCode,
  error,
  request,
}: {
  email: string
  code: string
  setCode: (v: string) => void
  error?: string | undefined
  request: (email: string) => Promise<void>
}) {
  const { t } = useTranslation()
  const [left, setLeft] = useState(0)
  const [sending, setSending] = useState(false)
  useEffect(() => {
    if (left <= 0) return
    const id = setTimeout(() => setLeft((n) => n - 1), 1000)
    return () => clearTimeout(id)
  }, [left])
  const send = async () => {
    if (!looksLikeEmail(email)) {
      Toast.show({ content: t('publicForm.emailFirst') })
      return
    }
    setSending(true)
    try {
      await request(email.trim())
      setLeft(60)
      Toast.show({ icon: 'success', content: t('publicForm.codeSent', { email: email.trim() }) })
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setSending(false)
    }
  }
  return (
    <section className="pf-email" data-field="code">
      <div className="pf-email-head">
        <Icon name="mail" size={18} />
        <span>{t('publicForm.email')}</span>
      </div>
      <p className="pf-email-hint">{t('publicForm.emailHint')}</p>
      <div className="pf-code-row">
        <Input
          className="pf-code-input"
          aria-label={t('publicForm.code')}
          placeholder={t('publicForm.codePlaceholder')}
          inputMode="numeric"
          maxLength={6}
          autoComplete="one-time-code"
          value={code}
          onChange={(v) => setCode(v.replace(/\D/g, ''))}
        />
        <Button
          size="middle"
          color="primary"
          fill="outline"
          disabled={left > 0 || sending}
          loading={sending}
          onClick={send}
        >
          {left > 0 ? t('publicForm.resendIn', { s: left }) : t('publicForm.getCode')}
        </Button>
      </div>
      {error && (
        <p className="pf-field-error" role="alert">
          {error}
        </p>
      )}
    </section>
  )
}

/** 提交成功：提示语、进度链接（复制 / 查看）、再填一份。 */
export function SuccessView({ result, onAgain }: { result: PublicSubmitResult; onAgain: () => void }) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  const path = result.statusUrl ? statusPath(result.statusUrl) : undefined
  return (
    <section className="pf-success" data-testid="pf-success">
      <div className="pf-success-icon" aria-hidden="true">
        <Icon name="check" size={32} />
      </div>
      <h1 className="pf-notice-title">{t('publicForm.successTitle')}</h1>
      <p className="pf-success-msg">{result.message}</p>
      {result.statusUrl && (
        <div className="pf-status-link">
          <p className="pf-status-hint">{t('publicForm.statusHint')}</p>
          <div className="pf-link-box">
            <Icon name="link" size={16} />
            <span className="pf-link-text">{result.statusUrl}</span>
          </div>
          <div className="pf-link-actions">
            <Button
              size="small"
              onClick={() => {
                void copyText(result.statusUrl ?? '').then((ok) => ok && setCopied(true))
              }}
            >
              {copied ? t('publicForm.copied') : t('publicForm.copyLink')}
            </Button>
            {path && (
              <Link className="pf-link-btn" to={path}>
                {t('publicForm.openStatus')}
              </Link>
            )}
          </div>
        </div>
      )}
      <Button fill="none" color="primary" onClick={onAgain}>
        {t('publicForm.again')}
      </Button>
    </section>
  )
}
