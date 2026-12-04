import { Component, computed, EventEmitter, OnInit, Output } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Overview } from '../api';
import { Page } from '../page';
import { BytesPipe, LocalTimePipe, PageErrorComponent } from '../shared';

export type ConsolePage = 'overview' | 'agents' | 'tokens' | 'tasks' | 'admin';

@Component({
  selector: 'lr-overview',
  standalone: true,
  imports: [FormsModule, BytesPipe, LocalTimePipe, PageErrorComponent],
  templateUrl: './overview.component.html',
})
export class OverviewComponent extends Page<Overview> implements OnInit {
  @Output() readonly navigate = new EventEmitter<ConsolePage>();
  readonly billing = computed(() => this.session.config()?.billing_enabled ?? false);
  readonly quota = computed(() => {
    const data = this.data();
    return data?.effective_plan.monthly_bytes
      ? Math.min(100, Math.round(data.used_bytes / data.effective_plan.monthly_bytes * 100))
      : 0;
  });
  code = '';

  ngOnInit() { this.refresh(); }
  override refresh() { this.load(this.api.overview()); }

  redeem() {
    this.save(this.api.redeem(this.code.trim()), (result) => {
      this.code = '';
      const message = result.kind === 'plan'
        ? `已激活 ${result.plan_id} 套餐`
        : `已到账 ${new BytesPipe().transform(result.bonus_bytes)} 流量加油包`;
      this.session.notify(message);
      this.refresh();
    });
  }
}
