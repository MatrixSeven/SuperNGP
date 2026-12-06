package certificates

import (
	"context"
	"errors"
	"strconv"

	ali "github.com/alibabacloud-go/alidns-20150109/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tc "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/dnspod/v20210323"
)

type aliDNS struct{ client *ali.Client }

func newAliDNS(creds map[string]string) (*aliDNS, error) {
	region := creds["region"]
	if region == "" {
		region = "cn-hangzhou"
	}
	cfg := new(openapi.Config).SetRegionId(region).
		SetEndpoint("alidns.aliyuncs.com").
		SetAccessKeyId(creds["accessKeyId"]).
		SetAccessKeySecret(creds["accessKeySecret"]).
		SetConnectTimeout(5000).SetReadTimeout(10000)
	if token := creds["securityToken"]; token != "" {
		cfg.SetSecurityToken(token)
	}
	client, err := ali.NewClient(cfg)
	return &aliDNS{client}, err
}

func (a *aliDNS) list(ctx context.Context, zone string) ([]DNSRecord, error) {
	records := []DNSRecord{}
	for page := int64(1); ; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := a.client.DescribeDomainRecords(new(ali.DescribeDomainRecordsRequest).
			SetDomainName(zone).SetPageNumber(page).SetPageSize(100))
		if err != nil {
			return nil, err
		}
		if result.Body == nil || result.Body.DomainRecords == nil {
			return records, nil
		}
		items := result.Body.DomainRecords.Record
		for _, item := range items {
			records = append(records, DNSRecord{
				ID: get(item.RecordId), Zone: zone, Name: get(item.RR), Type: get(item.Type),
				Value: get(item.Value), TTL: int(get(item.TTL)), Line: get(item.Line),
			})
		}
		if len(items) == 0 || int64(len(records)) >= get(result.Body.TotalCount) {
			return records, nil
		}
	}
}

func (a *aliDNS) apply(ctx context.Context, record DNSRecord) (DNSRecord, error) {
	if err := ctx.Err(); err != nil {
		return DNSRecord{}, err
	}
	if record.Line == "" {
		record.Line = "default"
	}
	if record.ID != "" {
		_, err := a.client.UpdateDomainRecord(new(ali.UpdateDomainRecordRequest).
			SetRecordId(record.ID).SetRR(record.Name).SetType(record.Type).
			SetValue(record.Value).SetTTL(int64(record.TTL)).SetLine(record.Line))
		return record, err
	}
	response, err := a.client.AddDomainRecord(new(ali.AddDomainRecordRequest).
		SetDomainName(record.Zone).SetRR(record.Name).SetType(record.Type).
		SetValue(record.Value).SetTTL(int64(record.TTL)).SetLine(record.Line))
	if err != nil {
		return DNSRecord{}, err
	}
	if response.Body == nil || get(response.Body.RecordId) == "" {
		return DNSRecord{}, errors.New("AliDNS did not return a record ID")
	}
	record.ID = *response.Body.RecordId
	return record, nil
}

func (a *aliDNS) remove(ctx context.Context, record DNSRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.client.DeleteDomainRecord(new(ali.DeleteDomainRecordRequest).SetRecordId(record.ID))
	return err
}

type tencentDNS struct{ client *tc.Client }

func newTencentDNS(creds map[string]string) (*tencentDNS, error) {
	credential := common.NewCredential(creds["secretId"], creds["secretKey"])
	if token := creds["sessionToken"]; token != "" {
		credential = common.NewTokenCredential(creds["secretId"], creds["secretKey"], token)
	}
	cfg := profile.NewClientProfile()
	cfg.HttpProfile.Endpoint = "dnspod.tencentcloudapi.com"
	cfg.HttpProfile.ReqTimeout = 12
	client, err := tc.NewClient(credential, creds["region"], cfg)
	return &tencentDNS{client}, err
}

func (t *tencentDNS) list(ctx context.Context, zone string) ([]DNSRecord, error) {
	records := []DNSRecord{}
	const pageSize = 100
	for offset := uint64(0); ; offset += pageSize {
		request := tc.NewDescribeRecordListRequest()
		request.Domain, request.Offset, request.Limit = common.StringPtr(zone), common.Uint64Ptr(offset), common.Uint64Ptr(pageSize)
		response, err := t.client.DescribeRecordListWithContext(ctx, request)
		if err != nil {
			return nil, err
		}
		if response.Response == nil {
			return records, nil
		}
		items := response.Response.RecordList
		for _, item := range items {
			records = append(records, DNSRecord{
				ID: strconv.FormatUint(get(item.RecordId), 10), Zone: zone, Name: get(item.Name), Type: get(item.Type),
				Value: get(item.Value), TTL: int(get(item.TTL)), Line: get(item.Line),
			})
		}
		if len(items) < pageSize {
			return records, nil
		}
	}
}

func (t *tencentDNS) apply(ctx context.Context, record DNSRecord) (DNSRecord, error) {
	if record.Line == "" {
		record.Line = "默认"
	}
	if record.ID != "" {
		id, err := strconv.ParseUint(record.ID, 10, 64)
		if err != nil {
			return DNSRecord{}, err
		}
		request := tc.NewModifyRecordRequest()
		request.Domain, request.RecordId = common.StringPtr(record.Zone), common.Uint64Ptr(id)
		request.SubDomain, request.RecordType = common.StringPtr(record.Name), common.StringPtr(record.Type)
		request.RecordLine, request.Value = common.StringPtr(record.Line), common.StringPtr(record.Value)
		request.TTL = common.Uint64Ptr(uint64(record.TTL))
		_, err = t.client.ModifyRecordWithContext(ctx, request)
		return record, err
	}
	request := tc.NewCreateRecordRequest()
	request.Domain, request.SubDomain = common.StringPtr(record.Zone), common.StringPtr(record.Name)
	request.RecordType, request.RecordLine = common.StringPtr(record.Type), common.StringPtr(record.Line)
	request.Value, request.TTL = common.StringPtr(record.Value), common.Uint64Ptr(uint64(record.TTL))
	response, err := t.client.CreateRecordWithContext(ctx, request)
	if err != nil {
		return DNSRecord{}, err
	}
	if response.Response == nil || get(response.Response.RecordId) == 0 {
		return DNSRecord{}, errors.New("DNSPod did not return a record ID")
	}
	record.ID = strconv.FormatUint(*response.Response.RecordId, 10)
	return record, nil
}

func (t *tencentDNS) remove(ctx context.Context, record DNSRecord) error {
	id, err := strconv.ParseUint(record.ID, 10, 64)
	if err != nil {
		return err
	}
	request := tc.NewDeleteRecordRequest()
	request.Domain, request.RecordId = common.StringPtr(record.Zone), common.Uint64Ptr(id)
	_, err = t.client.DeleteRecordWithContext(ctx, request)
	return err
}

func get[T any](v *T) T {
	if v != nil {
		return *v
	}
	var zero T
	return zero
}
