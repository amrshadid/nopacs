import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class CatalogOrder(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CATALOG_ORDER_UNSPECIFIED: _ClassVar[CatalogOrder]
    CATALOG_ORDER_NEWEST: _ClassVar[CatalogOrder]
    CATALOG_ORDER_LABEL: _ClassVar[CatalogOrder]
    CATALOG_ORDER_STUDY_DATE: _ClassVar[CatalogOrder]
    CATALOG_ORDER_SERIES_DESCRIPTION: _ClassVar[CatalogOrder]
    CATALOG_ORDER_VISIT: _ClassVar[CatalogOrder]
CATALOG_ORDER_UNSPECIFIED: CatalogOrder
CATALOG_ORDER_NEWEST: CatalogOrder
CATALOG_ORDER_LABEL: CatalogOrder
CATALOG_ORDER_STUDY_DATE: CatalogOrder
CATALOG_ORDER_SERIES_DESCRIPTION: CatalogOrder
CATALOG_ORDER_VISIT: CatalogOrder

class Patient(_message.Message):
    __slots__ = ("label", "study_count", "instance_count", "size_bytes", "archive_time", "update_time", "id", "topics", "counts_withheld")
    LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_COUNT_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_COUNT_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    ARCHIVE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    label: str
    study_count: int
    instance_count: int
    size_bytes: int
    archive_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    id: str
    topics: _containers.RepeatedScalarFieldContainer[str]
    counts_withheld: bool
    def __init__(self, label: _Optional[str] = ..., study_count: _Optional[int] = ..., instance_count: _Optional[int] = ..., size_bytes: _Optional[int] = ..., archive_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., id: _Optional[str] = ..., topics: _Optional[_Iterable[str]] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class Study(_message.Message):
    __slots__ = ("patient_label", "label", "study_instance_uid", "study_date", "modalities", "series_count", "instance_count", "size_bytes", "storage", "receiver", "archive_time", "update_time", "values_withheld", "id", "patient_id", "visit_number", "visit_index", "topics", "counts_withheld", "study_description")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    STUDY_DATE_FIELD_NUMBER: _ClassVar[int]
    MODALITIES_FIELD_NUMBER: _ClassVar[int]
    SERIES_COUNT_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_COUNT_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    ARCHIVE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    VALUES_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    VISIT_NUMBER_FIELD_NUMBER: _ClassVar[int]
    VISIT_INDEX_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    STUDY_DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    label: str
    study_instance_uid: str
    study_date: str
    modalities: _containers.RepeatedScalarFieldContainer[str]
    series_count: int
    instance_count: int
    size_bytes: int
    storage: str
    receiver: str
    archive_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    values_withheld: bool
    id: str
    patient_id: str
    visit_number: int
    visit_index: int
    topics: _containers.RepeatedScalarFieldContainer[str]
    counts_withheld: bool
    study_description: str
    def __init__(self, patient_label: _Optional[str] = ..., label: _Optional[str] = ..., study_instance_uid: _Optional[str] = ..., study_date: _Optional[str] = ..., modalities: _Optional[_Iterable[str]] = ..., series_count: _Optional[int] = ..., instance_count: _Optional[int] = ..., size_bytes: _Optional[int] = ..., storage: _Optional[str] = ..., receiver: _Optional[str] = ..., archive_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., values_withheld: _Optional[bool] = ..., id: _Optional[str] = ..., patient_id: _Optional[str] = ..., visit_number: _Optional[int] = ..., visit_index: _Optional[int] = ..., topics: _Optional[_Iterable[str]] = ..., counts_withheld: _Optional[bool] = ..., study_description: _Optional[str] = ...) -> None: ...

class Defacing(_message.Message):
    __slots__ = ("defaced", "reason", "method", "head_overlap", "mask_in_view", "voxels_changed")
    DEFACED_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    METHOD_FIELD_NUMBER: _ClassVar[int]
    HEAD_OVERLAP_FIELD_NUMBER: _ClassVar[int]
    MASK_IN_VIEW_FIELD_NUMBER: _ClassVar[int]
    VOXELS_CHANGED_FIELD_NUMBER: _ClassVar[int]
    defaced: bool
    reason: str
    method: str
    head_overlap: float
    mask_in_view: float
    voxels_changed: int
    def __init__(self, defaced: _Optional[bool] = ..., reason: _Optional[str] = ..., method: _Optional[str] = ..., head_overlap: _Optional[float] = ..., mask_in_view: _Optional[float] = ..., voxels_changed: _Optional[int] = ...) -> None: ...

class Series(_message.Message):
    __slots__ = ("patient_label", "study_label", "label", "series_instance_uid", "modality", "series_description", "series_number", "instance_count", "size_bytes", "storage", "manifest_sha256", "receiver", "archive_time", "update_time", "values_withheld", "id", "study_id", "patient_id", "run_number", "topics", "defacing", "counts_withheld", "protocol_name", "body_part_examined", "manufacturer", "image_type", "magnetic_field_strength", "slice_thickness", "repetition_time", "echo_time")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    SERIES_DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    SERIES_NUMBER_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_COUNT_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SHA256_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    ARCHIVE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    VALUES_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_NUMBER_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    DEFACING_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    PROTOCOL_NAME_FIELD_NUMBER: _ClassVar[int]
    BODY_PART_EXAMINED_FIELD_NUMBER: _ClassVar[int]
    MANUFACTURER_FIELD_NUMBER: _ClassVar[int]
    IMAGE_TYPE_FIELD_NUMBER: _ClassVar[int]
    MAGNETIC_FIELD_STRENGTH_FIELD_NUMBER: _ClassVar[int]
    SLICE_THICKNESS_FIELD_NUMBER: _ClassVar[int]
    REPETITION_TIME_FIELD_NUMBER: _ClassVar[int]
    ECHO_TIME_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    label: str
    series_instance_uid: str
    modality: str
    series_description: str
    series_number: int
    instance_count: int
    size_bytes: int
    storage: str
    manifest_sha256: str
    receiver: str
    archive_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    values_withheld: bool
    id: str
    study_id: str
    patient_id: str
    run_number: int
    topics: _containers.RepeatedScalarFieldContainer[str]
    defacing: Defacing
    counts_withheld: bool
    protocol_name: str
    body_part_examined: str
    manufacturer: str
    image_type: _containers.RepeatedScalarFieldContainer[str]
    magnetic_field_strength: float
    slice_thickness: float
    repetition_time: float
    echo_time: float
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., label: _Optional[str] = ..., series_instance_uid: _Optional[str] = ..., modality: _Optional[str] = ..., series_description: _Optional[str] = ..., series_number: _Optional[int] = ..., instance_count: _Optional[int] = ..., size_bytes: _Optional[int] = ..., storage: _Optional[str] = ..., manifest_sha256: _Optional[str] = ..., receiver: _Optional[str] = ..., archive_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., values_withheld: _Optional[bool] = ..., id: _Optional[str] = ..., study_id: _Optional[str] = ..., patient_id: _Optional[str] = ..., run_number: _Optional[int] = ..., topics: _Optional[_Iterable[str]] = ..., defacing: _Optional[_Union[Defacing, _Mapping]] = ..., counts_withheld: _Optional[bool] = ..., protocol_name: _Optional[str] = ..., body_part_examined: _Optional[str] = ..., manufacturer: _Optional[str] = ..., image_type: _Optional[_Iterable[str]] = ..., magnetic_field_strength: _Optional[float] = ..., slice_thickness: _Optional[float] = ..., repetition_time: _Optional[float] = ..., echo_time: _Optional[float] = ...) -> None: ...

class MaskNotice(_message.Message):
    __slots__ = ("changes", "kept", "text")
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    KEPT_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    changes: _containers.RepeatedScalarFieldContainer[str]
    kept: _containers.RepeatedScalarFieldContainer[str]
    text: str
    def __init__(self, changes: _Optional[_Iterable[str]] = ..., kept: _Optional[_Iterable[str]] = ..., text: _Optional[str] = ...) -> None: ...

class SearchInstance(_message.Message):
    __slots__ = ("patient_label", "study_label", "series_label", "series_instance_uid", "sop_instance_uid", "sop_class_uid", "instance_number", "size_bytes", "archive_time", "series_id", "study_id", "patient_id", "values_withheld")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    SOP_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    SOP_CLASS_UID_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_NUMBER_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    ARCHIVE_TIME_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    VALUES_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    series_label: str
    series_instance_uid: str
    sop_instance_uid: str
    sop_class_uid: str
    instance_number: int
    size_bytes: int
    archive_time: _timestamp_pb2.Timestamp
    series_id: str
    study_id: str
    patient_id: str
    values_withheld: bool
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., series_instance_uid: _Optional[str] = ..., sop_instance_uid: _Optional[str] = ..., sop_class_uid: _Optional[str] = ..., instance_number: _Optional[int] = ..., size_bytes: _Optional[int] = ..., archive_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., series_id: _Optional[str] = ..., study_id: _Optional[str] = ..., patient_id: _Optional[str] = ..., values_withheld: _Optional[bool] = ...) -> None: ...

class ListPatientsRequest(_message.Message):
    __slots__ = ("tenant", "label_prefix", "start_time", "end_time", "order", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LABEL_PREFIX_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    label_prefix: str
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    order: CatalogOrder
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., label_prefix: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., order: _Optional[_Union[CatalogOrder, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListPatientsResponse(_message.Message):
    __slots__ = ("patients", "next_page_token", "total_count", "mask_notice")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_COUNT_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    patients: _containers.RepeatedCompositeFieldContainer[Patient]
    next_page_token: str
    total_count: int
    mask_notice: MaskNotice
    def __init__(self, patients: _Optional[_Iterable[_Union[Patient, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_count: _Optional[int] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class GetPatientRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetPatientResponse(_message.Message):
    __slots__ = ("patient", "mask_notice")
    PATIENT_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    patient: Patient
    mask_notice: MaskNotice
    def __init__(self, patient: _Optional[_Union[Patient, _Mapping]] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class BatchGetPatientsRequest(_message.Message):
    __slots__ = ("tenant", "ids")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    IDS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    ids: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, tenant: _Optional[str] = ..., ids: _Optional[_Iterable[str]] = ...) -> None: ...

class BatchGetPatientsResponse(_message.Message):
    __slots__ = ("patients", "mask_notice")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    patients: _containers.RepeatedCompositeFieldContainer[Patient]
    mask_notice: MaskNotice
    def __init__(self, patients: _Optional[_Iterable[_Union[Patient, _Mapping]]] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class ListStudiesRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "patient_id", "label_prefix", "study_date_start", "study_date_end", "modality", "receiver", "start_time", "end_time", "order", "page_size", "page_token", "changed_since")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    LABEL_PREFIX_FIELD_NUMBER: _ClassVar[int]
    STUDY_DATE_START_FIELD_NUMBER: _ClassVar[int]
    STUDY_DATE_END_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    CHANGED_SINCE_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    patient_id: str
    label_prefix: str
    study_date_start: str
    study_date_end: str
    modality: str
    receiver: str
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    order: CatalogOrder
    page_size: int
    page_token: str
    changed_since: _timestamp_pb2.Timestamp
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., patient_id: _Optional[str] = ..., label_prefix: _Optional[str] = ..., study_date_start: _Optional[str] = ..., study_date_end: _Optional[str] = ..., modality: _Optional[str] = ..., receiver: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., order: _Optional[_Union[CatalogOrder, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., changed_since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListStudiesResponse(_message.Message):
    __slots__ = ("studies", "next_page_token", "total_count", "mask_notice")
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_COUNT_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    studies: _containers.RepeatedCompositeFieldContainer[Study]
    next_page_token: str
    total_count: int
    mask_notice: MaskNotice
    def __init__(self, studies: _Optional[_Iterable[_Union[Study, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_count: _Optional[int] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class GetStudyRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetStudyResponse(_message.Message):
    __slots__ = ("study", "mask_notice")
    STUDY_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    study: Study
    mask_notice: MaskNotice
    def __init__(self, study: _Optional[_Union[Study, _Mapping]] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class BatchGetStudiesRequest(_message.Message):
    __slots__ = ("tenant", "ids")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    IDS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    ids: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, tenant: _Optional[str] = ..., ids: _Optional[_Iterable[str]] = ...) -> None: ...

class BatchGetStudiesResponse(_message.Message):
    __slots__ = ("studies", "mask_notice")
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    studies: _containers.RepeatedCompositeFieldContainer[Study]
    mask_notice: MaskNotice
    def __init__(self, studies: _Optional[_Iterable[_Union[Study, _Mapping]]] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class ListSeriesRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "patient_id", "study_id", "label_prefix", "modality", "series_description_prefix", "receiver", "start_time", "end_time", "order", "page_size", "page_token", "without_defacing_record")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    LABEL_PREFIX_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    SERIES_DESCRIPTION_PREFIX_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    WITHOUT_DEFACING_RECORD_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    patient_id: str
    study_id: str
    label_prefix: str
    modality: str
    series_description_prefix: str
    receiver: str
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    order: CatalogOrder
    page_size: int
    page_token: str
    without_defacing_record: bool
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., label_prefix: _Optional[str] = ..., modality: _Optional[str] = ..., series_description_prefix: _Optional[str] = ..., receiver: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., order: _Optional[_Union[CatalogOrder, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., without_defacing_record: _Optional[bool] = ...) -> None: ...

class ListSeriesResponse(_message.Message):
    __slots__ = ("series", "next_page_token", "total_count", "mask_notice")
    SERIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_COUNT_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    series: _containers.RepeatedCompositeFieldContainer[Series]
    next_page_token: str
    total_count: int
    mask_notice: MaskNotice
    def __init__(self, series: _Optional[_Iterable[_Union[Series, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_count: _Optional[int] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...

class GetSeriesRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "series_label", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    series_label: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetSeriesResponse(_message.Message):
    __slots__ = ("series", "mask_notice")
    SERIES_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    series: Series
    mask_notice: MaskNotice
    def __init__(self, series: _Optional[_Union[Series, _Mapping]] = ..., mask_notice: _Optional[_Union[MaskNotice, _Mapping]] = ...) -> None: ...
