// /admin/browser：浏览器插件企业统一部署（第 21.10.1 节，ADR-475）：扩展 ID、更新地址与组策略片段下载。

import { useTranslation } from '@zeokeel/i18n'
import { CopyButton, downloadText, Toolbar, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Descriptions, Typography } from 'antd'
import { type BrowserDeployInfo, deployFiles } from './browserDeploy.ts'

const mono = { fontFamily: tokens.font.familyMono }

export function BrowserDeployView({ data }: { data: BrowserDeployInfo }) {
  const { t } = useTranslation()
  const files = deployFiles(data)
  const copyable = (text: string, action: string) => (
    <span>
      <Typography.Text style={mono}>{text}</Typography.Text>{' '}
      <CopyButton text={text} label={t('browserDeploy.copy')} copiedLabel={t('browserDeploy.copied')} action={action} />
    </span>
  )
  return (
    <>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
        {t('browserDeploy.intro')}
      </Typography.Paragraph>
      {!data.available || !data.extensionId ? (
        <Alert
          type="warning"
          showIcon
          data-zk="browser-deploy-unavailable"
          title={t('browserDeploy.unavailable')}
          description={
            <div>
              <div>{data.reason}</div>
              <div style={{ marginTop: tokens.space[1] }}>{t('browserDeploy.unavailableHint')}</div>
            </div>
          }
        />
      ) : (
        <>
          <Descriptions
            column={1}
            size="small"
            bordered
            data-zk="browser-deploy-info"
            style={{ marginBottom: tokens.space[4] }}
          >
            <Descriptions.Item label={t('browserDeploy.extensionId')}>
              {copyable(data.extensionId, 'copy-extension-id')}
            </Descriptions.Item>
            <Descriptions.Item label={t('browserDeploy.version')}>{data.version}</Descriptions.Item>
            <Descriptions.Item label={t('browserDeploy.updateUrl')}>
              {copyable(data.updateUrl ?? '', 'copy-update-url')}
            </Descriptions.Item>
            <Descriptions.Item label={t('browserDeploy.platformUrl')}>
              <Typography.Text style={mono}>{data.platformUrl}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label={t('browserDeploy.crx')}>
              <Typography.Link href={data.crxUrl} data-action="download-crx">
                {t('browserDeploy.crxDownload')}
              </Typography.Link>
            </Descriptions.Item>
          </Descriptions>
          <Toolbar
            actions={files.map((f) => (
              <Button
                key={f.key}
                data-action={`download-${f.key}`}
                onClick={() => downloadText(f.name, f.content, f.mime)}
              >
                {t(`browserDeploy.${f.key}`)}
              </Button>
            ))}
          >
            <Typography.Text strong>{t('browserDeploy.downloadsTitle')}</Typography.Text>
          </Toolbar>
          <Typography.Paragraph style={{ marginBottom: tokens.space[2] }}>
            {t('browserDeploy.steps')}
          </Typography.Paragraph>
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
            {t('browserDeploy.note')}
          </Typography.Paragraph>
        </>
      )}
    </>
  )
}

export function BrowserDeployCard({ deploy }: { deploy?: BrowserDeployInfo }) {
  const { t } = useTranslation()
  return (
    <Card data-zk="browser-deploy" title={t('browserDeploy.title')}>
      {deploy ? (
        <BrowserDeployView data={deploy} />
      ) : (
        <Alert
          type="info"
          showIcon
          title={t('browserDeploy.unavailable')}
          description={t('browserDeploy.unavailableHint')}
        />
      )}
    </Card>
  )
}
