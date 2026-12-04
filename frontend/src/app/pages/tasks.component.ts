import { Component, OnInit } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { TaskHistory } from '../api';
import { Page } from '../page';
import { BytesPipe, LocalTimePipe, PageErrorComponent } from '../shared';

@Component({
  selector: 'lr-tasks',
  standalone: true,
  imports: [FormsModule, BytesPipe, LocalTimePipe, PageErrorComponent],
  templateUrl: './tasks.component.html',
})
export class TasksComponent extends Page<TaskHistory> implements OnInit {
  readonly statuses = new Map([
    ['pending', { label: '待领取', tone: 'pending' }],
    ['claimed', { label: '执行中', tone: 'pending' }],
    ['done', { label: '已完成', tone: 'good' }],
    ['failed', { label: '失败', tone: 'failed' }],
    ['expired', { label: '已过期', tone: '' }],
  ]);
  readonly types = new Map([['collect_logs', '采集日志'], ['ping', 'Ping'], ['deploy_package', '部署更新包']]);
  agentId = '';
  since = '72h';
  include = '';

  ngOnInit() { this.refresh(); }
  override refresh() { this.load(this.api.taskHistory()); }

  collect() {
    const include = this.include.split(',').map((part) => part.trim()).filter(Boolean);
    this.save(this.api.collect(this.agentId, this.since.trim() || '72h', include), () => {
      this.session.notify('采集任务已下发');
      this.refresh();
    });
  }

  fileURL(id: string) { return `/api/files/${encodeURIComponent(id)}`; }
}
