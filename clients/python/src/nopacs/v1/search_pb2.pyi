import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import catalog_pb2 as _catalog_pb2
from nopacs.v1 import job_pb2 as _job_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class SearchLevel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SEARCH_LEVEL_UNSPECIFIED: _ClassVar[SearchLevel]
    SEARCH_LEVEL_SERIES: _ClassVar[SearchLevel]
    SEARCH_LEVEL_STUDY: _ClassVar[SearchLevel]
    SEARCH_LEVEL_PATIENT: _ClassVar[SearchLevel]
    SEARCH_LEVEL_INSTANCE: _ClassVar[SearchLevel]
SEARCH_LEVEL_UNSPECIFIED: SearchLevel
SEARCH_LEVEL_SERIES: SearchLevel
SEARCH_LEVEL_STUDY: SearchLevel
SEARCH_LEVEL_PATIENT: SearchLevel
SEARCH_LEVEL_INSTANCE: SearchLevel

class BackfillAttributeRequest(_message.Message):
    __slots__ = ("tenant", "attribute")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    attribute: str
    def __init__(self, tenant: _Optional[str] = ..., attribute: _Optional[str] = ...) -> None: ...

class BackfillAttributeResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: _job_pb2.Job
    def __init__(self, job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ...) -> None: ...

class AddSearchAttributeRequest(_message.Message):
    __slots__ = ("tenant", "attribute")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    attribute: str
    def __init__(self, tenant: _Optional[str] = ..., attribute: _Optional[str] = ...) -> None: ...

class AddSearchAttributeResponse(_message.Message):
    __slots__ = ("attribute", "job")
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    JOB_FIELD_NUMBER: _ClassVar[int]
    attribute: SearchAttribute
    job: _job_pb2.Job
    def __init__(self, attribute: _Optional[_Union[SearchAttribute, _Mapping]] = ..., job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ...) -> None: ...

class RemoveSearchAttributeRequest(_message.Message):
    __slots__ = ("tenant", "attribute")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    attribute: str
    def __init__(self, tenant: _Optional[str] = ..., attribute: _Optional[str] = ...) -> None: ...

class RemoveSearchAttributeResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: _job_pb2.Job
    def __init__(self, job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ...) -> None: ...

class SearchRequest(_message.Message):
    __slots__ = ("tenant", "level", "query", "page_size", "page_token", "count", "facet", "order", "saved_search")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    FACET_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    SAVED_SEARCH_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    level: SearchLevel
    query: str
    page_size: int
    page_token: str
    count: bool
    facet: str
    order: _containers.RepeatedCompositeFieldContainer[SearchOrder]
    saved_search: str
    def __init__(self, tenant: _Optional[str] = ..., level: _Optional[_Union[SearchLevel, str]] = ..., query: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., count: _Optional[bool] = ..., facet: _Optional[str] = ..., order: _Optional[_Iterable[_Union[SearchOrder, _Mapping]]] = ..., saved_search: _Optional[str] = ...) -> None: ...

class SearchOrder(_message.Message):
    __slots__ = ("field", "descending")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    DESCENDING_FIELD_NUMBER: _ClassVar[int]
    field: str
    descending: bool
    def __init__(self, field: _Optional[str] = ..., descending: _Optional[bool] = ...) -> None: ...

class SearchResponse(_message.Message):
    __slots__ = ("patients", "studies", "series", "next_page_token", "total_count", "total_is_lower_bound", "facet", "instances", "mask_notice", "total_fewer_than", "originals_may_be_omitted")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_COUNT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_IS_LOWER_BOUND_FIELD_NUMBER: _ClassVar[int]
    FACET_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    MASK_NOTICE_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FEWER_THAN_FIELD_NUMBER: _ClassVar[int]
    ORIGINALS_MAY_BE_OMITTED_FIELD_NUMBER: _ClassVar[int]
    patients: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Patient]
    studies: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Study]
    series: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Series]
    next_page_token: str
    total_count: int
    total_is_lower_bound: bool
    facet: _containers.RepeatedCompositeFieldContainer[FacetValue]
    instances: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.SearchInstance]
    mask_notice: _catalog_pb2.MaskNotice
    total_fewer_than: int
    originals_may_be_omitted: bool
    def __init__(self, patients: _Optional[_Iterable[_Union[_catalog_pb2.Patient, _Mapping]]] = ..., studies: _Optional[_Iterable[_Union[_catalog_pb2.Study, _Mapping]]] = ..., series: _Optional[_Iterable[_Union[_catalog_pb2.Series, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_count: _Optional[int] = ..., total_is_lower_bound: _Optional[bool] = ..., facet: _Optional[_Iterable[_Union[FacetValue, _Mapping]]] = ..., instances: _Optional[_Iterable[_Union[_catalog_pb2.SearchInstance, _Mapping]]] = ..., mask_notice: _Optional[_Union[_catalog_pb2.MaskNotice, _Mapping]] = ..., total_fewer_than: _Optional[int] = ..., originals_may_be_omitted: _Optional[bool] = ...) -> None: ...

class FacetValue(_message.Message):
    __slots__ = ("value", "count", "fewer_than")
    VALUE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    FEWER_THAN_FIELD_NUMBER: _ClassVar[int]
    value: str
    count: int
    fewer_than: int
    def __init__(self, value: _Optional[str] = ..., count: _Optional[int] = ..., fewer_than: _Optional[int] = ...) -> None: ...

class ListSearchAttributesRequest(_message.Message):
    __slots__ = ("tenant",)
    TENANT_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    def __init__(self, tenant: _Optional[str] = ...) -> None: ...

class ListSearchAttributesResponse(_message.Message):
    __slots__ = ("attributes", "catalog_fields", "instance_attributes", "series_owing", "counts_withheld")
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    CATALOG_FIELDS_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    SERIES_OWING_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    attributes: _containers.RepeatedCompositeFieldContainer[SearchAttribute]
    catalog_fields: _containers.RepeatedCompositeFieldContainer[SearchCatalogField]
    instance_attributes: _containers.RepeatedCompositeFieldContainer[SearchAttribute]
    series_owing: int
    counts_withheld: bool
    def __init__(self, attributes: _Optional[_Iterable[_Union[SearchAttribute, _Mapping]]] = ..., catalog_fields: _Optional[_Iterable[_Union[SearchCatalogField, _Mapping]]] = ..., instance_attributes: _Optional[_Iterable[_Union[SearchAttribute, _Mapping]]] = ..., series_owing: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class SearchAttribute(_message.Message):
    __slots__ = ("field", "ready", "series_skipped", "description", "kind", "example", "multi", "sortable", "aliases", "alias_level", "extra", "state", "counts_withheld")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    READY_FIELD_NUMBER: _ClassVar[int]
    SERIES_SKIPPED_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    EXAMPLE_FIELD_NUMBER: _ClassVar[int]
    MULTI_FIELD_NUMBER: _ClassVar[int]
    SORTABLE_FIELD_NUMBER: _ClassVar[int]
    ALIASES_FIELD_NUMBER: _ClassVar[int]
    ALIAS_LEVEL_FIELD_NUMBER: _ClassVar[int]
    EXTRA_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    field: str
    ready: bool
    series_skipped: int
    description: str
    kind: str
    example: str
    multi: bool
    sortable: bool
    aliases: _containers.RepeatedScalarFieldContainer[str]
    alias_level: str
    extra: bool
    state: str
    counts_withheld: bool
    def __init__(self, field: _Optional[str] = ..., ready: _Optional[bool] = ..., series_skipped: _Optional[int] = ..., description: _Optional[str] = ..., kind: _Optional[str] = ..., example: _Optional[str] = ..., multi: _Optional[bool] = ..., sortable: _Optional[bool] = ..., aliases: _Optional[_Iterable[str]] = ..., alias_level: _Optional[str] = ..., extra: _Optional[bool] = ..., state: _Optional[str] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class SearchCatalogField(_message.Message):
    __slots__ = ("field", "level", "description", "kind", "example", "sortable", "aliases")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    EXAMPLE_FIELD_NUMBER: _ClassVar[int]
    SORTABLE_FIELD_NUMBER: _ClassVar[int]
    ALIASES_FIELD_NUMBER: _ClassVar[int]
    field: str
    level: str
    description: str
    kind: str
    example: str
    sortable: bool
    aliases: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, field: _Optional[str] = ..., level: _Optional[str] = ..., description: _Optional[str] = ..., kind: _Optional[str] = ..., example: _Optional[str] = ..., sortable: _Optional[bool] = ..., aliases: _Optional[_Iterable[str]] = ...) -> None: ...

class SavedSearch(_message.Message):
    __slots__ = ("name", "level", "query", "query_withheld", "order", "description", "shared", "owner_key_id", "owner_holder", "created", "updated", "etag", "description_withheld")
    NAME_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    QUERY_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    SHARED_FIELD_NUMBER: _ClassVar[int]
    OWNER_KEY_ID_FIELD_NUMBER: _ClassVar[int]
    OWNER_HOLDER_FIELD_NUMBER: _ClassVar[int]
    CREATED_FIELD_NUMBER: _ClassVar[int]
    UPDATED_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    name: str
    level: SearchLevel
    query: str
    query_withheld: bool
    order: _containers.RepeatedCompositeFieldContainer[SearchOrder]
    description: str
    shared: bool
    owner_key_id: str
    owner_holder: str
    created: _timestamp_pb2.Timestamp
    updated: _timestamp_pb2.Timestamp
    etag: str
    description_withheld: bool
    def __init__(self, name: _Optional[str] = ..., level: _Optional[_Union[SearchLevel, str]] = ..., query: _Optional[str] = ..., query_withheld: _Optional[bool] = ..., order: _Optional[_Iterable[_Union[SearchOrder, _Mapping]]] = ..., description: _Optional[str] = ..., shared: _Optional[bool] = ..., owner_key_id: _Optional[str] = ..., owner_holder: _Optional[str] = ..., created: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., updated: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ..., description_withheld: _Optional[bool] = ...) -> None: ...

class SaveSearchRequest(_message.Message):
    __slots__ = ("tenant", "name", "level", "query", "order", "description", "shared", "replace", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    SHARED_FIELD_NUMBER: _ClassVar[int]
    REPLACE_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    level: SearchLevel
    query: str
    order: _containers.RepeatedCompositeFieldContainer[SearchOrder]
    description: str
    shared: bool
    replace: bool
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ..., level: _Optional[_Union[SearchLevel, str]] = ..., query: _Optional[str] = ..., order: _Optional[_Iterable[_Union[SearchOrder, _Mapping]]] = ..., description: _Optional[str] = ..., shared: _Optional[bool] = ..., replace: _Optional[bool] = ..., etag: _Optional[str] = ...) -> None: ...

class SaveSearchResponse(_message.Message):
    __slots__ = ("saved_search",)
    SAVED_SEARCH_FIELD_NUMBER: _ClassVar[int]
    saved_search: SavedSearch
    def __init__(self, saved_search: _Optional[_Union[SavedSearch, _Mapping]] = ...) -> None: ...

class GetSavedSearchRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class GetSavedSearchResponse(_message.Message):
    __slots__ = ("saved_search",)
    SAVED_SEARCH_FIELD_NUMBER: _ClassVar[int]
    saved_search: SavedSearch
    def __init__(self, saved_search: _Optional[_Union[SavedSearch, _Mapping]] = ...) -> None: ...

class ListSavedSearchesRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListSavedSearchesResponse(_message.Message):
    __slots__ = ("saved_searches", "next_page_token")
    SAVED_SEARCHES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    saved_searches: _containers.RepeatedCompositeFieldContainer[SavedSearch]
    next_page_token: str
    def __init__(self, saved_searches: _Optional[_Iterable[_Union[SavedSearch, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class DeleteSavedSearchRequest(_message.Message):
    __slots__ = ("tenant", "name", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ..., etag: _Optional[str] = ...) -> None: ...

class DeleteSavedSearchResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...
