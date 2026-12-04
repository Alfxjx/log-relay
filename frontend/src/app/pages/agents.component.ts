import { Component, OnInit, signal } from '@angular/core';
import { tap } from 'rxjs';
import { ActionDialogComponent } from '../action-dialog.component';
import { Agent, AgentSetup } from '../api';
import { Page } from '../page';
import { LocalTimePipe, PageErrorComponent } from '../shared';

@Component({
  selector: 'lr-agents',
  standalone: true,
  imports: [ActionDialogComponent, LocalTimePipe, PageErrorComponent],
  templateUrl: './agents.component.html',
})
export class AgentsComponent extends Page<Agent[]> implements OnInit {
  readonly setup = signal<AgentSetup | null>(null);

  ngOnInit() { this.refresh(); }
  override refresh() { this.load(this.api.agents()); }

  add(dialog: ActionDialogComponent) {
    dialog.open({
      title: '新增设备', label: '设备名称', submit: '创建设备',
      run: (name) => this.api.createAgent(name).pipe(tap((setup) => {
        this.setup.set(setup);
        this.refresh();
      })),
    });
  }

  ping(id: string) {
    this.save(this.api.ping(id), () => this.session.notify('已发送 Ping 任务'));
  }

  remove(dialog: ActionDialogComponent, id: string) {
    dialog.open({
      title: '删除设备', description: '设备令牌将同时被吊销。', submit: '删除设备', danger: true,
      run: () => this.api.deleteAgent(id).pipe(tap(() => {
        this.session.notify('已删除设备');
        this.refresh();
      })),
    });
  }
}
