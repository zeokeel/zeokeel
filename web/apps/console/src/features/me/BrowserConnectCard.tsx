// /me/browser 顶部「连接浏览器」：安装引导 → 连接这台浏览器（连接码）→ 已连接设备（在线/最近在线、移除）（ADR-191、194）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Popconfirm, Skeleton, Space, Tabs, Typography } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  type BrowserDevice,
  type BrowserDeviceList,
  type BrowserPairing,
  browserLabel,
  DEVICE_LIST_QUERY_KEY,
  DEVICE_POLL_MS,
  DEVICE_POLL_PAIRING_MS,
  deviceIsNew,
  deviceListQuery,
  pairHashFragment,
  pairRemainingSeconds,
  revokeDevice,
  startPairing,
  stripPairHash,
} from './browserDevices.ts'

function setPairHash(fragment: string | null) {
  if (typeof window === 'undefined') return
  const base = stripPairHash(window.location.pathname + window.location.search + window.location.hash)
  window.history.replaceState(window.history.state, '', fragment ? base + fragment : base)
}

/** 安装引导：下载平台内嵌的插件包，Chrome / Edge「加载已解压的扩展程序」步骤。 */
export function InstallGuide({ downloadUrl, version }: { downloadUrl: string; version?: string }) {
  const { t } = useTranslation()
  const steps = (browser: 'chrome' | 'edge') => (
    <ol data-zk={`install-steps-${browser}`} style={{ margin: 0, paddingLeft: tokens.space[5], lineHeight: 1.9 }}>
      <li>{t('meBrowserConnect.stepDownload')}</li>
      <li>{t('meBrowserConnect.stepUnzip')}</li>
      <li>
        {t(browser === 'edge' ? 'meBrowserConnect.stepOpenEdge' : 'meBrowserConnect.stepOpenChrome')}{' '}
        <Typography.Text code copyable>
          {browser === 'edge' ? 'edge://extensions' : 'chrome://extensions'}
        </Typography.Text>
      </li>
      <li>{t(browser === 'edge' ? 'meBrowserConnect.stepDevModeEdge' : 'meBrowserConnect.stepDevModeChrome')}</li>
      <li>{t('meBrowserConnect.stepLoad')}</li>
      <li>{t('meBrowserConnect.stepPin')}</li>
    </ol>
  )
  return (
    <div data-zk="browser-install" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <Space wrap>
        <Button href={downloadUrl} download data-action="browser-download">
          {t('meBrowserConnect.download')}
        </Button>
        {version ? (
          <Typography.Text type="secondary">{t('meBrowserConnect.version', { version })}</Typography.Text>
        ) : null}
      </Space>
      <Tabs
        size="small"
        items={[
          { key: 'chrome', label: 'Chrome', children: steps('chrome') },
          { key: 'edge', label: 'Edge', children: steps('edge') },
        ]}
      />
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('meBrowserConnect.desktopOnly')}
      </Typography.Text>
    </div>
  )
}

/** 连接码面板：倒计时、插件自动识别提示与手动输入兜底。 */
export function PairingPanel({
  pairing,
  now,
  onCancel,
  onRetry,
}: {
  pairing: BrowserPairing
  now: number
  onCancel: () => void
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const left = pairRemainingSeconds(pairing.expiresAt, now)
  const host = (() => {
    try {
      return new URL(pairing.bridgeUrl).host
    } catch {
      return ''
    }
  })()
  if (left <= 0) {
    return (
      <Alert
        data-zk="browser-pairing-expired"
        type="warning"
        showIcon
        title={t('meBrowserConnect.codeExpired')}
        action={
          <Button size="small" type="primary" onClick={onRetry} data-action="browser-pair-retry">
            {t('meBrowserConnect.newCode')}
          </Button>
        }
      />
    )
  }
  return (
    <div
      data-zk="browser-pairing"
      style={{
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        borderRadius: tokens.radius.card,
        padding: tokens.space[4],
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
      }}
    >
      <Typography.Text strong>{t('meBrowserConnect.pairingTitle')}</Typography.Text>
      <Typography.Text type="secondary">{t('meBrowserConnect.pairingAuto')}</Typography.Text>
      <Space align="baseline" size={tokens.space[3]}>
        <Typography.Text type="secondary">{t('meBrowserConnect.codeLabel')}</Typography.Text>
        <Typography.Text
          data-zk="browser-pair-code"
          copyable
          style={{ fontSize: tokens.font.size.xl, fontWeight: tokens.font.weight.semibold, letterSpacing: 2 }}
        >
          {pairing.code}
        </Typography.Text>
        <Typography.Text type="secondary">
          {t('meBrowserConnect.remaining', { minutes: Math.floor(left / 60), seconds: left % 60 })}
        </Typography.Text>
      </Space>
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('meBrowserConnect.pairingManual', { host })}
      </Typography.Text>
      <div>
        <Button size="small" onClick={onCancel} data-action="browser-pair-cancel">
          {t('common.cancel')}
        </Button>
      </div>
    </div>
  )
}

/** 一台已连接的浏览器。 */
export function DeviceRow({
  device,
  onRevoke,
  revoking,
}: {
  device: BrowserDevice
  onRevoke: () => void
  revoking: boolean
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const label = `${browserLabel(device.browser)} · ${device.name}`
  return (
    <div
      data-zk="browser-device"
      data-online={device.online ? 'true' : 'false'}
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: tokens.space[3],
        padding: `${tokens.space[2]}px 0`,
        borderBottom: `solid ${cssVar('color.border')}`,
        borderBottomWidth: 1,
      }}
    >
      <StatusTag tone={device.online ? 'success' : 'neutral'}>
        {device.online ? t('meBrowserConnect.online') : t('meBrowserConnect.offline')}
      </StatusTag>
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ fontWeight: tokens.font.weight.medium }}>
          {device.online ? t('meBrowserConnect.connectedAs', { name: label }) : label}
        </div>
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {device.online
            ? t('meBrowserConnect.onlineSince', { time: dt(device.connectedAt ?? device.createdAt) })
            : device.lastSeenAt
              ? t('meBrowserConnect.lastSeen', { time: dt(device.lastSeenAt) })
              : t('meBrowserConnect.neverSeen')}
        </Typography.Text>
      </div>
      <Popconfirm
        title={t('meBrowserConnect.revokeTitle')}
        description={t('meBrowserConnect.revokeDesc')}
        okText={t('meBrowserConnect.revokeOk')}
        cancelText={t('common.cancel')}
        okButtonProps={{ danger: true }}
        onConfirm={onRevoke}
      >
        <Button size="small" loading={revoking} data-action="browser-device-revoke">
          {t('meBrowserConnect.revoke')}
        </Button>
      </Popconfirm>
    </div>
  )
}

export function BrowserConnectView({
  data,
  pairing,
  now,
  pairBusy,
  revokingId,
  onPair,
  onCancelPair,
  onRevoke,
}: {
  data: BrowserDeviceList
  pairing: BrowserPairing | null
  now: number
  pairBusy: boolean
  revokingId: string | null
  onPair: () => void
  onCancelPair: () => void
  onRevoke: (d: BrowserDevice) => void
}) {
  const { t } = useTranslation()
  if (!data.enabled) {
    return (
      <Alert
        data-zk="browser-disabled"
        type="info"
        showIcon
        title={t('meBrowserConnect.disabledTitle')}
        description={t('meBrowserConnect.disabledDesc')}
      />
    )
  }
  if (!data.available) {
    return (
      <Alert
        data-zk="browser-unavailable"
        type="info"
        showIcon
        title={t('meBrowserConnect.unavailableTitle')}
        description={t('meBrowserConnect.unavailableDesc')}
      />
    )
  }
  const downloadUrl = data.extension.downloadUrl || '/browser/extension.zip'
  const hasDevices = data.devices.length > 0
  const anyOnline = data.devices.some((d) => d.online)
  const connectButton = (
    <Button
      type={anyOnline ? 'default' : 'primary'}
      onClick={onPair}
      loading={pairBusy}
      data-action="browser-pair-start"
    >
      {t('meBrowserConnect.connectThis')}
    </Button>
  )
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      {hasDevices ? (
        <div data-zk="browser-devices">
          {data.devices.map((d) => (
            <DeviceRow key={d.id} device={d} revoking={revokingId === d.id} onRevoke={() => onRevoke(d)} />
          ))}
        </div>
      ) : (
        <Typography.Text type="secondary" data-zk="browser-no-device">
          {t('meBrowserConnect.noDevice')}
        </Typography.Text>
      )}
      {pairing ? (
        <PairingPanel pairing={pairing} now={now} onCancel={onCancelPair} onRetry={onPair} />
      ) : hasDevices ? (
        <Space wrap>
          {connectButton}
          <Typography.Text type="secondary">{t('meBrowserConnect.anotherHint')}</Typography.Text>
        </Space>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          <Typography.Title level={5} style={{ margin: 0 }}>
            {t('meBrowserConnect.step1')}
          </Typography.Title>
          <InstallGuide downloadUrl={downloadUrl} version={data.extension.version} />
          <Typography.Title level={5} style={{ margin: 0 }}>
            {t('meBrowserConnect.step2')}
          </Typography.Title>
          <div>{connectButton}</div>
        </div>
      )}
      {hasDevices && !pairing ? (
        <details data-zk="browser-install-more">
          <summary style={{ cursor: 'pointer', color: tokens.color.primary }}>
            {t('meBrowserConnect.installMore')}
          </summary>
          <div style={{ marginTop: tokens.space[3] }}>
            <InstallGuide downloadUrl={downloadUrl} version={data.extension.version} />
          </div>
        </details>
      ) : null}
    </div>
  )
}

/** /me/browser 顶部卡片（带数据加载、配对轮询与移除）。 */
export function BrowserConnectCard({ now }: { now: number }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [pairing, setPairing] = useState<BrowserPairing | null>(null)
  const [revokingId, setRevokingId] = useState<string | null>(null)
  const since = useRef(0)
  const q = useQuery({
    ...deviceListQuery(client),
    refetchInterval: pairing ? DEVICE_POLL_PAIRING_MS : DEVICE_POLL_MS,
  })

  // 连接成功：配对开始后出现新的在线设备 → 提示并收起连接码。
  useEffect(() => {
    if (!pairing || !q.data) return
    const fresh = q.data.devices.find((d) => deviceIsNew(d, since.current))
    if (fresh) {
      setPairing(null)
      setPairHash(null)
      void message.success(
        t('meBrowserConnect.connectedToast', { name: `${browserLabel(fresh.browser)} · ${fresh.name}` }),
      )
    }
  }, [pairing, q.data, message, t])

  // 连接码过期：清除地址栏片段。
  useEffect(() => {
    if (pairing && pairRemainingSeconds(pairing.expiresAt, now) <= 0) setPairHash(null)
  }, [pairing, now])

  useEffect(() => () => setPairHash(null), [])

  const onPair = () => {
    void run(async () => {
      const p = await startPairing(client, idem())
      since.current = Date.now()
      setPairing(p)
      setPairHash(pairHashFragment(p.code, p.bridgeUrl))
    })
  }
  const onCancelPair = () => {
    setPairing(null)
    setPairHash(null)
  }
  const onRevoke = (d: BrowserDevice) => {
    setRevokingId(d.id)
    void run(async () => {
      try {
        await revokeDevice(client, d.id, idem())
        void message.success(t('meBrowserConnect.revoked'))
      } finally {
        setRevokingId(null)
        await qc.invalidateQueries({ queryKey: DEVICE_LIST_QUERY_KEY })
      }
    })
  }

  return (
    <Card data-zk="browser-connection" title={t('meBrowserConnect.title')}>
      {q.isError && q.data === undefined ? (
        <ErrorState size="inline" error={q.error} onRetry={() => void q.refetch()} />
      ) : q.isPending ? (
        <Skeleton active paragraph={{ rows: 2 }} />
      ) : (
        <BrowserConnectView
          data={q.data}
          pairing={pairing}
          now={now}
          pairBusy={busy && !revokingId}
          revokingId={revokingId}
          onPair={onPair}
          onCancelPair={onCancelPair}
          onRevoke={onRevoke}
        />
      )}
    </Card>
  )
}
