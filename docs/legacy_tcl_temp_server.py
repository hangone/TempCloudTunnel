#!/usr/bin/env python3
"""Create the cheapest sellable spot CVM across regions, or terminate a temp one.

The upstream TCL main.py is interactive and starts an SSH session. This
script keeps only what an agent needs: pick the lowest hourly spot price over
all regions, create one instance, wait for its public IP, save the login
details, and terminate it later.
"""

import argparse
import concurrent.futures
import ipaddress
import json
import os
import re
import secrets
import string
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent.parent
DEFAULT_CRED = str(BASE_DIR / "tcl-temp" / "cred.json")
DEFAULT_STATE = str(BASE_DIR / "tcl-temp" / "tcl-temp-instance.json")
INSTANCE_NAME_PREFIX = "tcl-"
BOOTSTRAP_REGION = "ap-guangzhou"
UBUNTU_PREFERENCE = ("22.04", "24.04", "20.04")
MAX_CREATE_ATTEMPTS = 15
SCAN_WORKERS = 8
STOCK_ORDER = {"EnoughStock": 0, "NormalStock": 1, "UnderStock": 2}


def fail(message):
    print(f"error: {message}", file=sys.stderr)
    raise SystemExit(1)


def sdk_error(exc):
    return f"{getattr(exc, 'code', type(exc).__name__)}: {getattr(exc, 'message', exc)}"


def with_retry(call, attempts=3):
    last_error = None
    for attempt in range(attempts):
        try:
            return call()
        except Exception as exc:
            last_error = exc
            if "RequestLimitExceeded" not in getattr(exc, "code", "") or attempt == attempts - 1:
                raise
            time.sleep(1.5 * (attempt + 1))
    raise last_error


def load_cred(path):
    try:
        data = json.loads(Path(path).read_text())
    except FileNotFoundError:
        fail(f"credential file not found: {path}")
    except json.JSONDecodeError as exc:
        fail(f"credential file is not JSON: {exc}")
    secret_id = data.get("SecretId") or data.get("SecretID")
    secret_key = data.get("SecretKey") or data.get("SecretKEY")
    if not secret_id or not secret_key:
        fail("credential file needs SecretId and SecretKey")
    return secret_id, secret_key


def clients(secret_id, secret_key, region):
    from tencentcloud.common import credential
    from tencentcloud.common.profile.client_profile import ClientProfile
    from tencentcloud.common.profile.http_profile import HttpProfile
    from tencentcloud.cvm.v20170312 import cvm_client
    from tencentcloud.vpc.v20170312 import vpc_client

    cred = credential.Credential(secret_id, secret_key)

    def make(endpoint, client_class):
        http = HttpProfile()
        http.endpoint = f"{endpoint}.tencentcloudapi.com"
        profile = ClientProfile(httpProfile=http)
        return client_class(cred, region, profile)

    return make("cvm", cvm_client.CvmClient), make("vpc", vpc_client.VpcClient)


def make_filter(name, values):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    item = cvm_models.Filter()
    item.Name = name
    item.Values = values
    return item


def list_regions(secret_id, secret_key):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    cvm, _ = clients(secret_id, secret_key, BOOTSTRAP_REGION)
    data = json.loads(with_retry(lambda: cvm.DescribeRegions(cvm_models.DescribeRegionsRequest())).to_json_string())
    regions = [item["Region"] for item in data.get("RegionSet") or []]
    if not regions:
        fail("DescribeRegions returned no regions")
    return sorted(regions)


def list_instances(cvm):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    instances = []
    offset = 0
    while True:
        req = cvm_models.DescribeInstancesRequest()
        req.Offset = offset
        req.Limit = 100
        data = json.loads(with_retry(lambda: cvm.DescribeInstances(req)).to_json_string())
        batch = data.get("InstanceSet") or []
        instances.extend(batch)
        offset += len(batch)
        if not batch or offset >= (data.get("TotalCount") or 0):
            return instances


def find_existing(secret_id, secret_key, regions):
    def scan(region):
        try:
            cvm, _ = clients(secret_id, secret_key, region)
            found = []
            for item in list_instances(cvm):
                name = item.get("InstanceName") or ""
                if not name.startswith(INSTANCE_NAME_PREFIX):
                    continue
                if item.get("InstanceState") != "RUNNING":
                    continue
                found.append(
                    {
                        "region": region,
                        "instance_id": item.get("InstanceId"),
                        "name": name,
                        "state": item.get("InstanceState"),
                        "ip": (item.get("PublicIpAddresses") or [None])[0],
                    }
                )
            return found, None
        except Exception as exc:
            return [], f"{region} {sdk_error(exc)}"

    existing = []
    errors = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=SCAN_WORKERS) as pool:
        futures = [pool.submit(scan, region) for region in regions]
        for future in concurrent.futures.as_completed(futures):
            found, error = future.result()
            existing.extend(found)
            if error:
                errors.append(error)
    return existing, errors


def infer_arch(cpu_type):
    name = (cpu_type or "").lower()
    if any(token in name for token in ("ampere", "arm", "kunpeng", "altra")):
        return "arm"
    if any(token in name for token in ("intel", "amd", "epyc", "xeon", "hygon", "zhaoxin")):
        return "x86_64"
    return None


def image_score(image):
    name = image.get("ImageName") or ""
    version = re.search(r"(\d{2}\.\d{2})", image.get("OsName") or "")
    preferred = UBUNTU_PREFERENCE.index(version.group(1)) if version and version.group(1) in UBUNTU_PREFERENCE else len(UBUNTU_PREFERENCE)
    extra = sum(token in name.upper() for token in ("GRID", "HCC", "TK4"))
    return (preferred, extra, "UEFI" in name.upper())


def pick_image(cvm, arch):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    req = cvm_models.DescribeImagesRequest()
    req.Filters = [make_filter("image-type", ["PUBLIC_IMAGE"]), make_filter("platform", ["Ubuntu"])]
    req.Limit = 100
    data = json.loads(cvm.DescribeImages(req).to_json_string())
    usable = []
    for image in data.get("ImageSet") or []:
        if image.get("Architecture") != arch:
            continue
        if image.get("ImageState") != "NORMAL" or image.get("ImageDeprecated"):
            continue
        if image.get("ImageSource") != "OFFICIAL":
            continue
        if not re.match(r"Ubuntu (Server )?\d{2}\.\d{2}", image.get("OsName") or ""):
            continue
        usable.append(image)
    if not usable:
        return None
    usable.sort(key=image_score)
    return usable[0].get("ImageId")


def hourly_price(price):
    if not isinstance(price, dict):
        return None
    if price.get("ChargeUnit") not in (None, "HOUR"):
        return None
    value = price.get("UnitPriceDiscount")
    if value is None:
        value = price.get("UnitPrice")
    return float(value) if value is not None else None


def scan_region(secret_id, secret_key, region, zone_filter, type_filter, image_override):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    try:
        cvm, _ = clients(secret_id, secret_key, region)
        req = cvm_models.DescribeZoneInstanceConfigInfosRequest()
        req.Filters = [make_filter("instance-charge-type", ["SPOTPAID"])]
        data = json.loads(with_retry(lambda: cvm.DescribeZoneInstanceConfigInfos(req)).to_json_string())
    except Exception as exc:
        return [], f"{region} {sdk_error(exc)}"

    candidates = []
    images = {}
    for item in data.get("InstanceTypeQuotaSet") or []:
        if item.get("Status") != "SELL":
            continue
        if zone_filter and item.get("Zone") != zone_filter:
            continue
        if type_filter and item.get("InstanceType") != type_filter:
            continue
        if item.get("Gpu") or item.get("GpuCount") or item.get("Fpga"):
            continue
        price = hourly_price(item.get("Price"))
        if price is None:
            continue
        arch = infer_arch(item.get("CpuType"))
        if arch is None and image_override is None:
            continue
        if image_override is not None:
            image_id = image_override
        else:
            if arch not in images:
                try:
                    images[arch] = pick_image(cvm, arch)
                except Exception:
                    images[arch] = None
            image_id = images[arch]
        if not image_id:
            continue
        candidates.append(
            {
                "region": region,
                "zone": item.get("Zone"),
                "instance_type": item.get("InstanceType"),
                "cpu": item.get("Cpu"),
                "memory": item.get("Memory"),
                "arch": arch or "unknown",
                "cpu_type": item.get("CpuType"),
                "image_id": image_id,
                "hourly": price,
                "stock": item.get("StatusCategory"),
            }
        )
    return candidates, None


def gather_candidates(secret_id, secret_key, regions, zone, instance_type, image_id):
    candidates = []
    errors = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=SCAN_WORKERS) as pool:
        futures = [
            pool.submit(scan_region, secret_id, secret_key, region, zone, instance_type, image_id)
            for region in regions
        ]
        for future in concurrent.futures.as_completed(futures):
            found, error = future.result()
            candidates.extend(found)
            if error:
                errors.append(error)
    candidates.sort(
        key=lambda item: (
            item["hourly"],
            STOCK_ORDER.get(item["stock"], 3),
            item["region"],
            item["zone"],
            item["instance_type"],
        )
    )
    return candidates, errors


def generate_password():
    special = "!@#%^*-_"
    alphabet = string.ascii_letters + string.digits + special
    while True:
        chars = [
            secrets.choice(string.ascii_lowercase),
            secrets.choice(string.ascii_uppercase),
            secrets.choice(string.digits),
            secrets.choice(special),
        ]
        chars.extend(secrets.choice(alphabet) for _ in range(14))
        secrets.SystemRandom().shuffle(chars)
        password = "".join(chars)
        if 8 <= len(password) <= 30:
            return password


def create_security_group(vpc, region, source_ip, name):
    from tencentcloud.vpc.v20170312 import models as vpc_models

    req = vpc_models.CreateSecurityGroupWithPoliciesRequest()
    cidr = source_ip if "/" in source_ip else f"{source_ip}/32"
    req.from_json_string(
        json.dumps(
            {
                "GroupName": name,
                "GroupDescription": "tcl-temp temporary server",
                "SecurityGroupPolicySet": {
                    "Ingress": [
                        {
                            "PolicyIndex": 0,
                            "Protocol": "TCP",
                            "Port": "22",
                            "CidrBlock": cidr,
                            "Action": "ACCEPT",
                        }
                    ],
                    "Egress": [
                        {
                            "PolicyIndex": 0,
                            "Protocol": "ALL",
                            "Port": "ALL",
                            "CidrBlock": "0.0.0.0/0",
                            "Action": "ACCEPT",
                        }
                    ],
                },
            }
        )
    )
    resp = vpc.CreateSecurityGroupWithPolicies(req)
    data = json.loads(resp.to_json_string())
    group = data.get("SecurityGroup") or {}
    group_id = group.get("SecurityGroupId") or data.get("SecurityGroupId")
    if not group_id:
        fail(f"security group creation returned no id: {data}")
    print(f"security_group {group_id} {region}")
    return group_id


def run_instance(cvm, candidate, name, password, group_id):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    params = {
        "InstanceChargeType": "SPOTPAID",
        "Placement": {"Zone": candidate["zone"]},
        "ImageId": candidate["image_id"],
        "InstanceType": candidate["instance_type"],
        "SystemDisk": {"DiskSize": 20},
        "InternetAccessible": {
            "InternetChargeType": "TRAFFIC_POSTPAID_BY_HOUR",
            "InternetMaxBandwidthOut": 10,
            "PublicIpAssigned": True,
        },
        "InstanceCount": 1,
        "InstanceName": name,
        "LoginSettings": {"Password": password},
        "SecurityGroupIds": [group_id],
        "EnhancedService": {
            "SecurityService": {"Enabled": True},
            "MonitorService": {"Enabled": True},
        },
    }
    req = cvm_models.RunInstancesRequest()
    req.from_json_string(json.dumps(params))
    resp = cvm.RunInstances(req)
    data = json.loads(resp.to_json_string())
    instance_ids = data.get("InstanceIdSet") or []
    if not instance_ids:
        fail(f"RunInstances returned no instance id: {data}")
    instance_id = instance_ids[0]
    print(f"instance_id {instance_id}")
    return instance_id


def wait_for_ip(cvm, instance_id, timeout=300):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    deadline = time.monotonic() + timeout
    last_state = None
    while time.monotonic() < deadline:
        req = cvm_models.DescribeInstancesRequest()
        req.from_json_string(json.dumps({"InstanceIds": [instance_id]}))
        resp = cvm.DescribeInstances(req)
        data = json.loads(resp.to_json_string())
        instances = data.get("InstanceSet") or []
        if instances:
            info = instances[0]
            last_state = info.get("InstanceState")
            public_ips = info.get("PublicIpAddresses") or []
            if last_state == "RUNNING" and public_ips:
                return public_ips[0]
        time.sleep(4)
    fail(f"instance {instance_id} did not get a public IP; last state: {last_state}")


def terminate_instance(cvm, instance_id):
    from tencentcloud.cvm.v20170312 import models as cvm_models

    req = cvm_models.TerminateInstancesRequest()
    req.from_json_string(json.dumps({"InstanceIds": [instance_id]}))
    cvm.TerminateInstances(req)


def save_state(path, state):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(state, indent=2, ensure_ascii=False) + "\n")
    os.chmod(path, 0o600)


def create(args):
    if args.source_ip:
        try:
            if "/" in args.source_ip:
                ipaddress.ip_network(args.source_ip, strict=False)
            else:
                ipaddress.ip_address(args.source_ip)
        except ValueError:
            fail(f"invalid --source-ip: {args.source_ip}")

    secret_id, secret_key = load_cred(args.cred)
    all_regions = list_regions(secret_id, secret_key)
    regions = all_regions
    if args.region:
        if args.region not in all_regions:
            fail(f"region not available: {args.region}")
        regions = [args.region]
    if args.security_group_id and not args.region:
        fail("--security-group-id requires --region")
    if args.image_id and not args.region:
        fail("--image-id requires --region")

    existing, existing_errors = find_existing(secret_id, secret_key, all_regions)
    if existing_errors:
        fail("could not verify existing tcl-* instances: " + "; ".join(existing_errors[:3]))
    if existing:
        for item in existing:
            print(f"existing {item['instance_id']} {item['name']} {item['state']} {item['ip']} {item['region']}")
        if not args.dry_run:
            print(f"reuse {existing[0]['instance_id']} {existing[0]['ip']}")
            return

    candidates, errors = gather_candidates(secret_id, secret_key, regions, args.zone, args.instance_type, args.image_id)
    if not candidates:
        details = existing_errors + errors
        fail("no sellable spot instance found" + (f"; {'; '.join(details[:5])}" if details else ""))

    for item in candidates[:5]:
        print(
            f"candidate {item['hourly']:.4f}/h {item['region']} {item['zone']} "
            f"{item['instance_type']} {item['cpu']}C{item['memory']}G {item['arch']} stock {item['stock']}"
        )
    if args.dry_run:
        chosen = candidates[0]
        print(
            f"plan {chosen['hourly']:.4f}/h {chosen['region']} {chosen['zone']} "
            f"{chosen['instance_type']} image {chosen['image_id']}"
        )
        return

    groups = {}
    last_error = None
    for candidate in candidates[:MAX_CREATE_ATTEMPTS]:
        region = candidate["region"]
        if region not in groups:
            _, vpc = clients(secret_id, secret_key, region)
            groups[region] = args.security_group_id or create_security_group(
                vpc, region, args.source_ip, f"tcl-temp-{int(time.time())}"
            )
        password = generate_password()
        print(f"create {candidate['hourly']:.4f}/h {candidate['region']} {candidate['zone']} {candidate['instance_type']}")
        try:
            cvm, _ = clients(secret_id, secret_key, region)
            instance_id = run_instance(cvm, candidate, args.name, password, groups[region])
        except Exception as exc:
            last_error = sdk_error(exc)
            print(f"skip {candidate['instance_type']} {region}: {last_error}", file=sys.stderr)
            continue
        try:
            ip = wait_for_ip(cvm, instance_id)
        except SystemExit:
            terminate_instance(cvm, instance_id)
            print(f"terminated {instance_id}", file=sys.stderr)
            raise

        state = {
            "instance_id": instance_id,
            "region": region,
            "zone": candidate["zone"],
            "ip": ip,
            "user": "ubuntu",
            "password": password,
            "security_group": groups[region],
            "instance_type": candidate["instance_type"],
            "image_id": candidate["image_id"],
            "arch": candidate["arch"],
            "price_hour": candidate["hourly"],
            "created": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        }
        save_state(args.state, state)
        print(f"ip {ip}")
        print(f"state {args.state}")
        print(f"ssh ubuntu@{ip}")
        return

    fail(f"could not create any candidate; last error: {last_error}")


def terminate(args):
    try:
        state = json.loads(Path(args.state).read_text())
    except FileNotFoundError:
        fail(f"state file not found: {args.state}")
    except json.JSONDecodeError as exc:
        fail(f"state file is not JSON: {exc}")

    instance_id = state.get("instance_id")
    region = state.get("region")
    if not instance_id or not region:
        fail("state file needs instance_id and region")

    secret_id, secret_key = load_cred(args.cred)
    cvm, _ = clients(secret_id, secret_key, region)
    terminate_instance(cvm, instance_id)
    print(f"terminated {instance_id}")


def main():
    parser = argparse.ArgumentParser(description="Create the cheapest spot CVM or terminate a temporary server")
    sub = parser.add_subparsers(dest="command", required=True)

    create_parser = sub.add_parser("create", help="create one spot instance at the lowest current price")
    create_parser.add_argument("--cred", default=DEFAULT_CRED)
    create_parser.add_argument("--state", default=DEFAULT_STATE)
    create_parser.add_argument("--name", default=f"tcl-temp-{int(time.time())}")
    create_parser.add_argument("--region", help="only consider this region")
    create_parser.add_argument("--zone", help="only consider this zone")
    create_parser.add_argument("--instance-type", help="only consider this instance type")
    create_parser.add_argument("--image-id", help="override the Ubuntu image")
    create_parser.add_argument("--source-ip", default="0.0.0.0/0", help="CIDR allowed to SSH to the instance (default 0.0.0.0/0)")
    create_parser.add_argument("--security-group-id", help="reuse an existing security group (requires --region)")
    create_parser.add_argument("--dry-run", action="store_true", help="print the plan without creating")
    create_parser.set_defaults(func=create)

    terminate_parser = sub.add_parser("terminate", help="terminate the instance in the state file")
    terminate_parser.add_argument("--cred", default=DEFAULT_CRED)
    terminate_parser.add_argument("--state", default=DEFAULT_STATE)
    terminate_parser.set_defaults(func=terminate)

    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
