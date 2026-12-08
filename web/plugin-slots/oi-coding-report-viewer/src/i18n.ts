import type { PluginLocale } from '@simulsys/plugin-bridge-sdk';

export interface Messages {
  titleInteractive: string;
  titleStandard: string;
  compactSummary: string;
  expandCases: string;
  caseRunsTitle: string;
  colCaseId: string;
  colVerdict: string;
  colUserExit: string;
  colInteractorExit: string;
  colFirstExited: string;
  colDuration: string;
  colMemory: string;
  firstUser: string;
  firstInteractor: string;
  firstSimultaneous: string;
  firstUnknown: string;
  timelineTitle: string;
  selectLog: string;
  noInteractiveLogs: string;
  loadingChunk: string;
  loadNextChunk: string;
  toggleRaw: string;
  toggleTimeline: string;
  bytesLoaded: string;
  sectionMeta: string;
  sectionUser: string;
  sectionInteractor: string;
  sectionStderr: string;
  sectionTout: string;
  sectionTruncated: string;
  waitingInit: string;
  readFailed: string;
}

const ZH_CN: Messages = {
  titleInteractive: 'OI 交互对局与双进程回放',
  titleStandard: 'OI 评测扩展视图',
  compactSummary: '本次评测为标准编程题，无交互对局日志（点击展开测点耗时摘要）',
  expandCases: '测点摘要',
  caseRunsTitle: '交互测点双进程状态',
  colCaseId: '测点',
  colVerdict: '判定',
  colUserExit: '选手进程 (顺序/退出码/信号)',
  colInteractorExit: '交互库进程 (顺序/退出码/信号)',
  colFirstExited: '先退出方',
  colDuration: '耗时 (CPU / 墙钟)',
  colMemory: '峰值内存',
  firstUser: '选手进程先退出',
  firstInteractor: '交互库先退出',
  firstSimultaneous: '同时退出',
  firstUnknown: '-',
  timelineTitle: '交互日志时间线 (Range 分块只读)',
  selectLog: '选择交互日志',
  noInteractiveLogs: '当前可见产物中无 interactive-*.log 日志',
  loadingChunk: '正在通过宿主代理分块读取...',
  loadNextChunk: '加载下一块',
  toggleRaw: '查看原始文本',
  toggleTimeline: '查看时间线',
  bytesLoaded: '已加载',
  sectionMeta: '测点摘要',
  sectionUser: '选手进程记录',
  sectionInteractor: '交互库进程记录',
  sectionStderr: '交互库诊断输出 (stderr)',
  sectionTout: '交互记录 (tout)',
  sectionTruncated: '日志已按上限截断',
  waitingInit: '正在等待宿主初始化上下文...',
  readFailed: '读取交互日志失败',
};

const EN_US: Messages = {
  titleInteractive: 'OI Interactive Dual-Process Replay',
  titleStandard: 'OI Evaluation Extension',
  compactSummary: 'Standard coding evaluation without interactive logs (expand for case timing summary)',
  expandCases: 'Case Summary',
  caseRunsTitle: 'Interactive Case Runs',
  colCaseId: 'Case',
  colVerdict: 'Verdict',
  colUserExit: 'User Process (order/code/sig)',
  colInteractorExit: 'Interactor (order/code/sig)',
  colFirstExited: 'First Exited',
  colDuration: 'Duration (CPU / Wall)',
  colMemory: 'Peak Memory',
  firstUser: 'User first',
  firstInteractor: 'Interactor first',
  firstSimultaneous: 'Simultaneous',
  firstUnknown: '-',
  timelineTitle: 'Interactive Log Timeline (Range Chunked)',
  selectLog: 'Select Interactive Log',
  noInteractiveLogs: 'No interactive-*.log artifacts visible in this report',
  loadingChunk: 'Reading chunk via host proxy...',
  loadNextChunk: 'Load Next Chunk',
  toggleRaw: 'Raw Log',
  toggleTimeline: 'Timeline',
  bytesLoaded: 'Loaded',
  sectionMeta: 'Case Summary',
  sectionUser: 'User Process',
  sectionInteractor: 'Interactor Process',
  sectionStderr: 'Interactor Stderr',
  sectionTout: 'Interactor Output (tout)',
  sectionTruncated: 'Log Truncated',
  waitingInit: 'Waiting for host context initialization...',
  readFailed: 'Failed to read interactive log',
};

export function getMessages(locale: PluginLocale): Messages {
  return locale === 'en-US' ? EN_US : ZH_CN;
}
