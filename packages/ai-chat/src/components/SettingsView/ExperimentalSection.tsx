/**
 * 设置 → 实验性功能：
 * 收录仍在验证与打磨中的实验性能力（各能力自身默认关闭；开启具体功能即确认接受启用实验能力）。
 * 当前收录：手机连接（MobileCpSettings）。
 */
import React from 'react';

import styles from './index.module.css';
import { MobileCpSettings } from './MobileCpSettings';

export const ExperimentalSection: React.FC = () => (
  <div className={styles.groups} data-testid="settings-experimental">
    <div className={styles.groups} data-testid="settings-phone">
      <MobileCpSettings />
    </div>
  </div>
);
