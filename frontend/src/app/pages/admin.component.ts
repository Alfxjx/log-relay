import { Component, OnInit } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { AdminOverview } from '../api';
import { Page } from '../page';
import { BytesPipe, PageErrorComponent } from '../shared';

@Component({
  selector: 'lr-admin',
  standalone: true,
  imports: [FormsModule, BytesPipe, PageErrorComponent],
  templateUrl: './admin.component.html',
})
export class AdminComponent extends Page<AdminOverview> implements OnInit {
  readonly code = { kind: 'plan', plan_id: 'pro', duration_days: 30, bonus_gb: 10, count: 5 };
  readonly grant = { plan_id: '', duration_days: 30, add_bonus_gb: 0 };
  tenant = '';

  ngOnInit() { this.refresh(); }
  override refresh() { this.load(this.api.adminOverview()); }

  createCodes() {
    this.save(this.api.createCodes(this.code), () => {
      this.session.notify('兑换码已生成');
      this.refresh();
    });
  }

  saveGrant() {
    this.save(this.api.grant(this.tenant.trim(), this.grant), () => {
      this.session.notify('租户配额已更新');
      this.refresh();
    });
  }
}
